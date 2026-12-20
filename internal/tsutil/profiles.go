package tsutil

import (
	"cmp"
	"fmt"
	"net/url"
	"slices"

	"tailscale.com/ipn"
)

// ProfileLabels returns a display label for each profile in profiles,
// keyed by profile ID. When private is true, real names are replaced
// with placeholders. When multiple profiles share a name, they are
// disambiguated by tailnet, control server host, or profile ID.
func ProfileLabels(profiles []ipn.LoginProfile, private bool) map[ipn.ProfileID]string {
	labels := make(map[ipn.ProfileID]string, len(profiles))
	if len(profiles) == 0 {
		return labels
	}
	if private {
		if len(profiles) == 1 {
			labels[profiles[0].ID] = "profile@example.com"
			return labels
		}
		ids := make([]ipn.ProfileID, len(profiles))
		for i, p := range profiles {
			ids[i] = p.ID
		}
		slices.Sort(ids)
		for i, id := range ids {
			labels[id] = fmt.Sprintf("profile-%d@example.com", i+1)
		}
		return labels
	}

	groups := make(map[string][]ipn.LoginProfile, len(profiles))
	for _, p := range profiles {
		groups[p.Name] = append(groups[p.Name], p)
	}
	for name, group := range groups {
		if len(group) == 1 {
			labels[group[0].ID] = name
			continue
		}
		disambiguateProfiles(labels, name, group)
	}
	return labels
}

func disambiguateProfiles(labels map[ipn.ProfileID]string, name string, group []ipn.LoginProfile) {
	// Step 1: try tailnet display/domain name, falling back to control host.
	q1 := make(map[ipn.ProfileID]string, len(group))
	c1 := make(map[string]int, len(group))
	for _, p := range group {
		q := profileTailnet(p)
		if q == "" || q == name {
			q = controlHost(p.ControlURL)
		}
		q1[p.ID] = q
		if q != "" {
			c1[q]++
		}
	}

	var rest []ipn.LoginProfile
	for _, p := range group {
		if q := q1[p.ID]; q != "" && c1[q] == 1 {
			labels[p.ID] = fmt.Sprintf("%s (%s)", name, q)
		} else {
			rest = append(rest, p)
		}
	}
	if len(rest) == 0 {
		return
	}

	// Step 2: for remaining collisions, try combining tailnet and control host.
	q2 := make(map[ipn.ProfileID]string, len(rest))
	c2 := make(map[string]int, len(rest))
	for _, p := range rest {
		tailnet := profileTailnet(p)
		host := controlHost(p.ControlURL)
		var q string
		switch {
		case tailnet != "" && host != "" && tailnet != host:
			q = tailnet + ", " + host
		case host != "":
			q = host
		default:
			q = tailnet
		}
		q2[p.ID] = q
		if q != "" {
			c2[q]++
		}
	}
	for _, p := range rest {
		if q := q2[p.ID]; q != "" && c2[q] == 1 {
			labels[p.ID] = fmt.Sprintf("%s (%s)", name, q)
		} else {
			labels[p.ID] = fmt.Sprintf("%s (%s)", name, p.ID)
		}
	}
}

func profileTailnet(p ipn.LoginProfile) string {
	return cmp.Or(p.NetworkProfile.DisplayName, p.NetworkProfile.DomainName)
}

func controlHost(rawURL string) string {
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Host
}
