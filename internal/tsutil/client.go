package tsutil

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/cmd/tailscale/cli"
	"tailscale.com/feature/taildrop"
	"tailscale.com/ipn"
	"tailscale.com/net/netcheck"
	"tailscale.com/net/netmon"
	"tailscale.com/tailcfg"
	"tailscale.com/types/logger"
	"tailscale.com/util/eventbus"
)

var (
	localClient    local.Client
	bus            = eventbus.New()
	monitor        = initMonitor()
	netcheckClient = netcheck.Client{
		NetMon: monitor,
		Logf:   logger.Discard,
	}
)

func initMonitor() *netmon.Monitor {
	monitor, err := netmon.New(bus, logger.Discard)
	if err != nil {
		slog.Error("init netmon monitor", "err", err)
	}
	return monitor
}

// Prefs returns the options of the local node.
func Prefs(ctx context.Context) (*ipn.Prefs, error) {
	return localClient.GetPrefs(ctx)
}

// cliFatal receives fatal errors from the runCLI call in progress, or
// is nil if there is none.
var cliFatal atomic.Pointer[chan error]

func init() {
	// The default exits the whole process.
	cli.Fatalf = func(format string, a ...any) {
		err := errors.New(strings.TrimSpace(fmt.Sprintf(format, a...)))
		slog.Error("fatal error from the Tailscale CLI", "err", err)
		if c := cliFatal.Load(); c != nil {
			select {
			case *c <- err:
			default:
			}
		}
		// The CLI doesn't expect this to return.
		runtime.Goexit()
	}
}

// runCLI calls run, which runs a command of the Tailscale CLI, and
// returns its error, including one that the CLI considers fatal. The
// CLI can report those from another goroutine, in which case ctx is
// canceled to end the command. Calls must not overlap, which
// [Bus.SetRunning] makes sure of.
func runCLI(ctx context.Context, run func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	fatal := make(chan error, 1)
	cliFatal.Store(&fatal)
	defer cliFatal.Store(nil)

	// Its own goroutine, as a fatal error ends the one it happens on.
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		err = run(ctx)
	}()

	select {
	case <-done:
	case ferr := <-fatal:
		cancel()
		<-done
		return ferr
	}
	select {
	case ferr := <-fatal:
		return ferr
	default:
		return err
	}
}

// Start connects the local peer to the Tailscale network.
func Start(ctx context.Context) error {
	return runCLI(ctx, func(ctx context.Context) error {
		return cli.RunWithContext(ctx, []string{"up"})
	})
}

// Stop disconnects the local peer from the Tailscale network.
func Stop(ctx context.Context) error {
	return runCLI(ctx, func(ctx context.Context) error {
		return cli.RunWithContext(ctx, []string{"down"})
	})
}

// ConcreteExitNode is a validated non-empty, non-automatic exit node ID.
type ConcreteExitNode struct {
	id tailcfg.StableNodeID
}

// ParseConcreteExitNode returns a ConcreteExitNode for id if it names a
// specific node rather than being empty or an automatic selector.
func ParseConcreteExitNode(id tailcfg.StableNodeID) (ConcreteExitNode, bool) {
	if id == "" {
		return ConcreteExitNode{}, false
	}
	if _, auto := ipn.ParseAutoExitNodeString(id); auto {
		return ConcreteExitNode{}, false
	}
	return ConcreteExitNode{id: id}, true
}

func (n ConcreteExitNode) ID() tailcfg.StableNodeID { return n.id }
func (n ConcreteExitNode) Valid() bool              { return n.id != "" }

func (n ConcreteExitNode) MarshalText() ([]byte, error) {
	return []byte(n.id), nil
}

func (n *ConcreteExitNode) UnmarshalText(text []byte) error {
	parsed, _ := ParseConcreteExitNode(tailcfg.StableNodeID(text))
	*n = parsed
	return nil
}

// ExitNode uses the specified peer as an exit node, or unsets
// an existing exit node if peer is an empty string. Unsetting it this
// way also makes Tailscale forget the previous exit node, so use
// [DisableExitNode] to turn exit node use off instead.
func ExitNode(ctx context.Context, peer tailcfg.StableNodeID) error {
	if peer == "" {
		var prefs ipn.Prefs
		prefs.ClearExitNode()
		_, err := localClient.EditPrefs(ctx, &ipn.MaskedPrefs{
			Prefs:           prefs,
			ExitNodeIDSet:   true,
			ExitNodeIPSet:   true,
			AutoExitNodeSet: true,
		})
		if err != nil {
			return fmt.Errorf("edit prefs: %w", err)
		}
		return nil
	}

	prefs := ipn.Prefs{
		ExitNodeID: peer,
	}
	_, err := localClient.EditPrefs(ctx, &ipn.MaskedPrefs{
		Prefs:         prefs,
		ExitNodeIDSet: true,
		ExitNodeIPSet: true,
	})
	if err != nil {
		return fmt.Errorf("edit prefs: %w", err)
	}

	return nil
}

// ExitNodeSelection is how an exit node is chosen when exit node use
// is turned on.
type ExitNodeSelection int

const (
	// SelectPreviousExitNode reuses the most recently used exit node.
	SelectPreviousExitNode ExitNodeSelection = iota

	// SelectRecommendedExitNode lets the daemon pick and keep
	// tracking the recommended exit node.
	SelectRecommendedExitNode
)

// ParseExitNodeSelection parses a setting value as written by
// [ExitNodeSelection.String]. Unknown values select the previous exit
// node.
func ParseExitNodeSelection(str string) ExitNodeSelection {
	if str == "recommended" {
		return SelectRecommendedExitNode
	}
	return SelectPreviousExitNode
}

func (sel ExitNodeSelection) String() string {
	if sel == SelectRecommendedExitNode {
		return "recommended"
	}
	return "previous"
}

// SetUseExitNode turns exit node use on or off. When turning it on,
// sel determines which exit node is used, with prev as the fallback
// concrete node for [SelectPreviousExitNode]. recommendedForPrevious
// reports whether [SelectPreviousExitNode] fell back to a recommended
// node.
func SetUseExitNode(ctx context.Context, use bool, sel ExitNodeSelection, prev ConcreteExitNode) (recommendedForPrevious bool, err error) {
	if use && sel == SelectRecommendedExitNode {
		err := useAutoExitNode(ctx)
		if err == nil {
			return false, nil
		}
		slog.Error("use automatic exit node", "err", err)
		return false, errors.Join(err, useSuggestedExitNode(ctx))
	}

	if !use {
		return false, DisableExitNode(ctx)
	}

	useErr := localClient.SetUseExitNode(ctx, true)
	if useErr != nil {
		if prev.Valid() {
			if err := ExitNode(ctx, prev.ID()); err == nil {
				return false, nil
			}
		}
		suggestErr := useSuggestedExitNode(ctx)
		if suggestErr == nil {
			return false, nil
		}
		return false, errors.Join(useErr, suggestErr)
	}

	return keepPreviousExitNode(ctx, prev)
}

// DisableExitNode turns exit node use off. Tailscale remembers the
// exit node that was in use, so [SelectPreviousExitNode] can get it
// back.
func DisableExitNode(ctx context.Context) error {
	if err := pinAutoExitNode(ctx); err != nil {
		slog.Error("pin automatic exit node before disabling", "err", err)
	}
	return localClient.SetUseExitNode(ctx, false)
}

func pinAutoExitNode(ctx context.Context) error {
	_, err := localClient.EditPrefs(ctx, &ipn.MaskedPrefs{
		AutoExitNodeSet: true,
	})
	if err != nil {
		return fmt.Errorf("edit prefs: %w", err)
	}
	return nil
}

func useAutoExitNode(ctx context.Context) error {
	_, err := localClient.EditPrefs(ctx, &ipn.MaskedPrefs{
		AutoExitNode:    ipn.AnyExitNode,
		AutoExitNodeSet: true,
	})
	if err != nil {
		return fmt.Errorf("edit prefs: %w", err)
	}
	return nil
}

// errNoRecommendedExitNode is returned when Tailscale has no exit node
// to recommend. Tailscale reports that as a suggestion with no ID, not
// as an error.
var errNoRecommendedExitNode = errors.New("no exit node to recommend")

func suggestExitNode(ctx context.Context) (tailcfg.StableNodeID, error) {
	suggested, err := localClient.SuggestExitNode(ctx)
	if err != nil {
		return "", fmt.Errorf("suggest exit node: %w", err)
	}
	if suggested.ID == "" {
		return "", errNoRecommendedExitNode
	}
	slog.Info("got suggested exit node", "id", suggested.ID, "name", suggested.Name, "location", suggested.Location)
	return suggested.ID, nil
}

func useSuggestedExitNode(ctx context.Context) error {
	id, err := suggestExitNode(ctx)
	if err != nil {
		return err
	}
	return ExitNode(ctx, id)
}

func keepPreviousExitNode(ctx context.Context, prev ConcreteExitNode) (recommendedForPrevious bool, err error) {
	prefs, err := Prefs(ctx)
	if err != nil {
		return false, fmt.Errorf("get prefs: %w", err)
	}
	if !prefs.AutoExitNode.IsSet() {
		return false, nil
	}

	id := prefs.ExitNodeID
	if prev.Valid() {
		id = prev.ID()
	} else if id == "" || id == ipn.UnresolvedExitNodeID {
		id, err = suggestExitNode(ctx)
		if err != nil {
			// Turn it back off rather than leave automatic selection on
			// with no node. Tailscale remembers automatic mode again.
			return false, errors.Join(err, localClient.SetUseExitNode(ctx, false))
		}
		recommendedForPrevious = true
	}

	if err := ExitNode(ctx, id); err != nil {
		return false, err
	}
	return recommendedForPrevious, nil
}

// AdvertiseExitNode enables and disables exit node advertisement for
// the current node.
func AdvertiseExitNode(ctx context.Context, enable bool) error {
	prefs, err := Prefs(ctx)
	if err != nil {
		return fmt.Errorf("get prefs: %w", err)
	}
	prefs.SetAdvertiseExitNode(enable)

	_, err = localClient.EditPrefs(ctx, &ipn.MaskedPrefs{
		Prefs:              *prefs,
		AdvertiseRoutesSet: true,
	})
	if err != nil {
		return fmt.Errorf("edit prefs: %w", err)
	}

	return nil
}

func AdvertiseRoutes(ctx context.Context, routes []netip.Prefix) error {
	prefs, err := Prefs(ctx)
	if err != nil {
		return fmt.Errorf("get prefs: %w", err)
	}
	exit := prefs.AdvertisesExitNode()
	prefs.AdvertiseRoutes = routes
	prefs.SetAdvertiseExitNode(exit)

	_, err = localClient.EditPrefs(ctx, &ipn.MaskedPrefs{
		Prefs:              *prefs,
		AdvertiseRoutesSet: true,
	})
	if err != nil {
		return fmt.Errorf("edit prefs: %w", err)
	}

	return nil
}

// AllowLANAccess enables and disables the ability for the current
// node to get access to the regular LAN that it is connected to while
// an exit node is in use.
func AllowLANAccess(ctx context.Context, allow bool) error {
	prefs := ipn.Prefs{
		ExitNodeAllowLANAccess: allow,
	}

	_, err := localClient.EditPrefs(ctx, &ipn.MaskedPrefs{
		Prefs:                     prefs,
		ExitNodeAllowLANAccessSet: true,
	})
	if err != nil {
		return fmt.Errorf("edit prefs: %w", err)
	}

	return nil
}

// AcceptRoutes sets whether or not all shared subnet routes from
// other nodes should be used by the local node.
func AcceptRoutes(ctx context.Context, accept bool) error {
	prefs := ipn.Prefs{
		RouteAll: accept,
	}

	_, err := localClient.EditPrefs(ctx, &ipn.MaskedPrefs{
		Prefs:       prefs,
		RouteAllSet: true,
	})
	if err != nil {
		return fmt.Errorf("edit prefs: %w", err)
	}

	return nil
}

// AcceptDNS sets whether or not the Tailscale DNS config should be
// used.
func AcceptDNS(ctx context.Context, accept bool) error {
	prefs := ipn.Prefs{
		CorpDNS: accept,
	}

	_, err := localClient.EditPrefs(ctx, &ipn.MaskedPrefs{
		Prefs:      prefs,
		CorpDNSSet: true,
	})
	if err != nil {
		return fmt.Errorf("edit prefs: %w", err)
	}

	return nil
}

// SetControlURL changes the URL of the control plane server used by
// the daemon. If controlURL is empty, the default Tailscale server is
// used.
func SetControlURL(ctx context.Context, controlURL string) error {
	prefs, err := Prefs(ctx)
	if err != nil {
		return fmt.Errorf("get prefs: %w", err)
	}
	prefs.ControlURL = controlURL

	err = localClient.Start(ctx, ipn.Options{
		UpdatePrefs: prefs,
	})
	if err != nil {
		return fmt.Errorf("start local client: %w", err)
	}

	return nil
}

func NetCheck(ctx context.Context, full bool) (*netcheck.Report, *tailcfg.DERPMap, error) {
	err := netcheckClient.Standalone(ctx, "")
	if err != nil {
		return nil, nil, fmt.Errorf("standalone: %w", err)
	}

	dm, err := localClient.CurrentDERPMap(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("current DERP map: %w", err)
	}

	if full {
		netcheckClient.MakeNextReportFull()
	}
	r, err := netcheckClient.GetReport(ctx, dm, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("get netcheck report: %w", err)
	}

	return r, dm, nil
}

func PushFile(ctx context.Context, target tailcfg.StableNodeID, size int64, name string, r io.Reader) error {
	return localClient.PushFile(ctx, target, size, name, r)
}

func getWaitingFile(ctx context.Context, name string) (io.ReadCloser, int64, error) {
	return localClient.GetWaitingFile(ctx, name)
}

func deleteWaitingFile(ctx context.Context, name string) error {
	return localClient.DeleteWaitingFile(ctx, name)
}

// isNoTaildrop reports whether err says that tailscaled has nowhere to
// keep received files, as when it's logged out. The LocalAPI sends
// errors as text, so errors.Is can't tell.
func isNoTaildrop(err error) bool {
	return err != nil && strings.Contains(err.Error(), taildrop.ErrNoTaildrop.Error())
}

// waitingFiles returns the files waiting to be saved. If none are and
// wait is at least a second, tailscaled answers once one is, or after
// wait, rounded down to seconds.
func waitingFiles(ctx context.Context, wait time.Duration) ([]apitype.WaitingFile, error) {
	return localClient.AwaitWaitingFiles(ctx, wait)
}

func FileTargets(ctx context.Context) ([]apitype.FileTarget, error) {
	return localClient.FileTargets(ctx)
}

// currentProfile returns the ID of the current login profile. It asks
// only for the current one, which ProfileStatus does before also
// listing them all.
func currentProfile(ctx context.Context) (ipn.ProfileID, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://"+apitype.LocalAPIHost+"/localapi/v0/profiles/current", nil)
	if err != nil {
		return "", err
	}
	res, err := localClient.DoLocalRequest(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		return "", fmt.Errorf("get current profile: %v: %s", res.Status, strings.TrimSpace(string(body)))
	}
	var profile ipn.LoginProfile
	if err := json.UnmarshalRead(res.Body, &profile); err != nil {
		return "", fmt.Errorf("get current profile: %w", err)
	}
	return profile.ID, nil
}

func getProfileStatus(ctx context.Context) (ipn.LoginProfile, []ipn.LoginProfile, error) {
	return localClient.ProfileStatus(ctx)
}

func switchProfile(ctx context.Context, id ipn.ProfileID) error {
	return localClient.SwitchProfile(ctx, id)
}

func StartLogin(ctx context.Context) error {
	return localClient.StartLoginInteractive(ctx)
}
