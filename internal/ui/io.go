package ui

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"codeberg.org/puregotk/puregotk/v4/gio"
	"deedles.dev/trayscale/internal/autosave"
	"deedles.dev/trayscale/internal/giofs"
	"deedles.dev/trayscale/internal/gutil"
	"deedles.dev/trayscale/internal/locale"
	"deedles.dev/trayscale/internal/tsutil"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
)

func copyWithDigest(dst io.Writer, src io.Reader, size int64) (fileDigest, error) {
	h := sha256.New()
	if _, err := io.CopyN(dst, io.TeeReader(src, h), size); err != nil {
		return fileDigest{}, err
	}
	var sum fileDigest
	h.Sum(sum[:0])
	return sum, nil
}

func (a *App) pushFile(ctx context.Context, peerID tailcfg.StableNodeID, file *gio.FileBase) {
	a.spin()
	defer a.stopSpin()

	slog := slog.With("peer", peerID, "path", gutil.FilePath(file))
	slog.Info("starting file push")

	r, size, name, err := giofs.Reader(ctx, file)
	if err != nil {
		slog.Error("open file", "err", err)
		return
	}
	defer r.Close()

	err = tsutil.PushFile(ctx, peerID, size, name, r)
	if err != nil {
		slog.Error("push file", "err", err)
		return
	}

	slog.Info("done pushing file")
}

// saveFile saves profile's waiting file to dest and then deletes it
// from the waiting files. It fails with tsutil.ErrProfileChanged,
// saving nothing, if profile isn't current when it opens the file. If
// profile isn't current when it deletes the file, it leaves it waiting
// for retryPendingDeletes, tells the user, and succeeds.
func (a *App) saveFile(ctx context.Context, profile ipn.ProfileID, file apitype.WaitingFile, dest *gio.FileBase) error {
	a.spin()
	defer a.stopSpin()

	slog := slog.With("path", gutil.FilePath(dest), "filename", file.Name)
	slog.Info("starting file save")

	r, size, err := a.files.Open(ctx, profile, file.Name)
	if err != nil {
		slog.Error("get file", "err", err)
		return err
	}
	defer r.Close()

	// Replace writes to a temporary name and only renames over the
	// destination when the stream is closed. Leaving it open leaves
	// hidden .goutputstream-* files and never updates an existing target.
	c, release := giofs.Cancellable(ctx)
	s, err := dest.Replace("", false, gio.GFileCreateNoneValue, c)
	release()
	if err = gutil.Err(err); err != nil {
		slog.Error("create file", "err", err)
		return err
	}

	w := giofs.NewWriter(ctx, &s.OutputStream)
	sum, copyErr := copyWithDigest(w, r, size)
	closeErr := w.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		slog.Error("write file", "err", err)
		return err
	}

	err = a.deleteSaved(ctx, profile, file, sum)
	if errors.Is(err, tsutil.ErrProfileChanged) {
		slog.Info("saved a file of another profile, so it stays waiting until that profile is current")
		a.toast(locale.Get("File saved. It will leave the incoming files the next time its account is active"))
		return nil
	}
	if err != nil {
		slog.Error("delete file", "err", err)
		return err
	}

	slog.Info("done saving file")
	return nil
}

func (a *App) deleteSaved(ctx context.Context, profile ipn.ProfileID, file apitype.WaitingFile, digest fileDigest) error {
	err := a.files.Delete(ctx, profile, file.Name)
	if errors.Is(err, tsutil.ErrProfileChanged) {
		gutil.IdleAdd(func() { a.pending.add(profile, file, digest) })
	}
	return err
}

func (a *App) waitingFileMatches(ctx context.Context, profile ipn.ProfileID, name string, want fileDigest) (bool, error) {
	if !want.valid() {
		return false, nil
	}
	r, size, err := a.files.Open(ctx, profile, name)
	if err != nil {
		return false, err
	}
	defer r.Close()

	got, err := copyWithDigest(io.Discard, r, size)
	if err != nil {
		return false, err
	}
	return got == want, nil
}

func (a *App) retryPendingDeletes(status *tsutil.FileStatus) {
	for _, item := range a.pending.take(status.Profile, status.Files) {
		file := item.File
		release, ok := a.autoSave.acquire(profileFile{profile: status.Profile, name: file.Name})
		if !ok {
			a.pending.add(status.Profile, file, item.SHA256)
			continue
		}
		go func() {
			var retryAutoSave bool
			defer func() {
				if retryAutoSave {
					gutil.IdleAdd(a.maybeAutoSaveFiles)
				}
			}()
			defer release()

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			ok, err := a.waitingFileMatches(ctx, status.Profile, file.Name, item.SHA256)
			if errors.Is(err, tsutil.ErrProfileChanged) {
				gutil.IdleAdd(func() { a.pending.add(status.Profile, file, item.SHA256) })
				return
			}
			if err != nil {
				slog.Error("verify saved file before delete", "filename", file.Name, "err", err)
				return
			}
			if !ok {
				slog.Info("skipping pending delete because waiting file changed", "filename", file.Name)
				retryAutoSave = true
				return
			}

			err = a.deleteSaved(ctx, status.Profile, file, item.SHA256)
			if err != nil && !errors.Is(err, tsutil.ErrProfileChanged) {
				slog.Error("delete saved file", "filename", file.Name, "err", err)
			}
		}()
	}
}

func (a *App) autoSaveSettings() (enabled bool, dir string) {
	if a.settings == nil {
		return false, ""
	}
	return a.settings.GetBoolean("taildrop-auto-save"), gutil.SettingsString(a.settings, "taildrop-auto-save-dir")
}

// clearAutoSaveFailures drops remembered auto-save failures so waiting
// files can be tried again (for example after the destination directory
// is fixed or the user reconfigures auto-save).
func (a *App) clearAutoSaveFailures() {
	a.autoSave.clearFailures()
}

// maybeAutoSaveFiles saves any waiting files when auto-save is enabled
// and a destination directory is configured. Safe to call from the GTK
// thread; work runs in background goroutines.
//
// A missing destination directory is logged once until the path becomes
// usable again. Individual save failures are remembered so the same
// waiting file is not retried on every poll (which would spam the log).
func (a *App) maybeAutoSaveFiles() {
	if a.waiting == nil {
		return
	}

	enabled, dir := a.autoSaveSettings()
	if !autosave.Enabled(enabled, dir) {
		return
	}

	if err := autosave.DirOK(dir); err != nil {
		if a.autoSave.markDirBad(dir) {
			slog.Error("taildrop auto-save directory unavailable", "dir", dir, "err", err)
		}
		return
	}
	a.autoSave.clearDirBad()

	profile := a.waiting.Profile
	waiting := make(map[string]apitype.WaitingFile, len(a.waiting.Files))
	for _, f := range a.waiting.Files {
		waiting[f.Name] = f
	}
	skip := a.autoSave.pruneAndSkip(profile, waiting)

	for _, name := range autosave.Files(enabled, dir, a.waiting.Files, skip) {
		attempt, ok := a.autoSave.start(profileFile{profile: profile, name: name})
		if !ok {
			continue
		}

		// Avoid overwriting an existing file; pick "name (1).ext", etc.
		dest := autosave.UniquePath(dir, name)
		go func(name, dest string, attempt autoSaveAttempt) {
			f := gio.FileNewForPath(dest)
			err := a.saveFile(context.Background(), profile, waiting[name], f)
			gutil.IdleAdd(func() {
				gutil.Obj(f).Unref()
				if a.autoSave.finish(attempt, err) {
					a.maybeAutoSaveFiles()
				}
			})
		}(name, dest, attempt)
	}
}

type profileFile struct {
	profile ipn.ProfileID
	name    string
}

type autoSaveAttempt struct {
	key profileFile
	gen uint64
}

type autoSaveState struct {
	mu       sync.Mutex
	inFlight map[profileFile]struct{}
	failed   map[profileFile]struct{}
	gen      uint64
	dirBad   string
}

func (s *autoSaveState) acquire(key profileFile) (release func(), ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, busy := s.inFlight[key]; busy {
		return nil, false
	}
	if s.inFlight == nil {
		s.inFlight = make(map[profileFile]struct{})
	}
	s.inFlight[key] = struct{}{}
	return func() {
		s.mu.Lock()
		delete(s.inFlight, key)
		s.mu.Unlock()
	}, true
}

func (s *autoSaveState) start(key profileFile) (autoSaveAttempt, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, busy := s.inFlight[key]; busy {
		return autoSaveAttempt{}, false
	}
	if s.inFlight == nil {
		s.inFlight = make(map[profileFile]struct{})
	}
	s.inFlight[key] = struct{}{}
	return autoSaveAttempt{key: key, gen: s.gen}, true
}

func (s *autoSaveState) finish(attempt autoSaveAttempt, err error) (retry bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.inFlight, attempt.key)
	if err == nil || errors.Is(err, tsutil.ErrProfileChanged) {
		return false
	}
	if attempt.gen != s.gen {
		return true
	}
	if s.failed == nil {
		s.failed = make(map[profileFile]struct{})
	}
	s.failed[attempt.key] = struct{}{}
	return false
}

func (s *autoSaveState) clearFailures() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen++
	clear(s.failed)
	s.dirBad = ""
}

func (s *autoSaveState) markDirBad(dir string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dirBad == dir {
		return false
	}
	s.dirBad = dir
	return true
}

func (s *autoSaveState) clearDirBad() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dirBad = ""
}

func (s *autoSaveState) pruneAndSkip(profile ipn.ProfileID, waiting map[string]apitype.WaitingFile) map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.failed {
		if key.profile == profile {
			if _, stillWaiting := waiting[key.name]; !stillWaiting {
				delete(s.failed, key)
			}
		}
	}
	skip := make(map[string]bool)
	for key := range s.inFlight {
		if key.profile == profile {
			skip[key.name] = true
		}
	}
	for key := range s.failed {
		if key.profile == profile {
			skip[key.name] = true
		}
	}
	return skip
}
