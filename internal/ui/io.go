package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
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

	h := sha256.New()
	w := giofs.NewWriter(ctx, &s.OutputStream)
	_, copyErr := io.CopyN(w, io.TeeReader(r, h), size)
	closeErr := w.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		slog.Error("write file", "err", err)
		return err
	}
	sum := hex.EncodeToString(h.Sum(nil))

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

// deleteSaved deletes profile's waiting file once it's been saved. If
// profile isn't current, it fails with tsutil.ErrProfileChanged and
// adds the file (with its saved SHA-256 digest) to a.pending, so that
// retryPendingDeletes deletes it once profile is current again. It's
// safe to call from any thread.
func (a *App) deleteSaved(ctx context.Context, profile ipn.ProfileID, file apitype.WaitingFile, sha256Hex string) error {
	err := a.files.Delete(ctx, profile, file.Name)
	if errors.Is(err, tsutil.ErrProfileChanged) {
		gutil.IdleAdd(func() { a.pending.add(profile, file, sha256Hex) })
	}
	return err
}

// waitingFileMatches reports whether profile's waiting file named name
// currently has the SHA-256 digest wantSHA256.
func (a *App) waitingFileMatches(ctx context.Context, profile ipn.ProfileID, name, wantSHA256 string) (bool, error) {
	if wantSHA256 == "" {
		return false, nil
	}
	r, size, err := a.files.Open(ctx, profile, name)
	if err != nil {
		return false, err
	}
	defer r.Close()

	h := sha256.New()
	if _, err := io.CopyN(h, r, size); err != nil {
		return false, err
	}
	return hex.EncodeToString(h.Sum(nil)) == wantSHA256, nil
}

// retryPendingDeletes deletes the files in a.pending that were saved
// from status's profile while another one was current, if they're
// still waiting with the same name, size, and SHA-256 digest. It runs
// on the main thread and verifies and deletes in the background.
func (a *App) retryPendingDeletes(status *tsutil.FileStatus) {
	for _, item := range a.pending.take(status.Profile, status.Files) {
		file := item.File
		// Taken by profile and name, so that maybeAutoSaveFiles doesn't
		// save it again without blocking other profiles.
		key := profileFile{profile: status.Profile, name: file.Name}
		if _, loaded := a.autoSaving.LoadOrStore(key, struct{}{}); loaded {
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
			defer a.autoSaving.Delete(key)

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
	a.autoSaveGen++
	a.autoSaveFailed.Range(func(key, _ any) bool {
		a.autoSaveFailed.Delete(key)
		return true
	})
	a.autoSaveDirBad = ""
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
		// Do not mark individual files failed: when the directory is
		// recreated, the next status update should resume saving.
		if a.autoSaveDirBad != dir {
			a.autoSaveDirBad = dir
			slog.Error("taildrop auto-save directory unavailable", "dir", dir, "err", err)
		}
		return
	}
	a.autoSaveDirBad = ""

	profile := a.waiting.Profile
	waiting := make(map[string]apitype.WaitingFile, len(a.waiting.Files))
	for _, f := range a.waiting.Files {
		waiting[f.Name] = f
	}
	// Drop failure memory for files that are no longer waiting in this
	// profile so a later re-transfer of the same name can be auto-saved
	// again without affecting other profiles.
	a.autoSaveFailed.Range(func(key, _ any) bool {
		file, ok := key.(profileFile)
		if !ok {
			a.autoSaveFailed.Delete(key)
			return true
		}
		if file.profile == profile {
			if _, stillWaiting := waiting[file.name]; !stillWaiting {
				a.autoSaveFailed.Delete(key)
			}
		}
		return true
	})

	skip := make(map[string]bool)
	a.autoSaving.Range(func(key, _ any) bool {
		if file, ok := key.(profileFile); ok && file.profile == profile {
			skip[file.name] = true
		}
		return true
	})
	a.autoSaveFailed.Range(func(key, _ any) bool {
		if file, ok := key.(profileFile); ok && file.profile == profile {
			skip[file.name] = true
		}
		return true
	})

	gen := a.autoSaveGen
	for _, name := range autosave.Files(enabled, dir, a.waiting.Files, skip) {
		key := profileFile{profile: profile, name: name}
		if _, loaded := a.autoSaving.LoadOrStore(key, struct{}{}); loaded {
			continue
		}

		// Avoid overwriting an existing file; pick "name (1).ext", etc.
		dest := autosave.UniquePath(dir, name)
		go func(name, dest string) {
			f := gio.FileNewForPath(dest)
			err := a.saveFile(context.Background(), profile, waiting[name], f)
			gutil.IdleAdd(func() {
				gutil.Obj(f).Unref()
				a.autoSaving.Delete(key)
				// A file of a profile that isn't current anymore is saved
				// once its profile's list arrives again.
				if err == nil || errors.Is(err, tsutil.ErrProfileChanged) {
					return
				}
				// Settings changed while this save was in flight: don't
				// poison the new configuration, and try again now.
				if a.autoSaveGen != gen {
					a.maybeAutoSaveFiles()
					return
				}
				a.autoSaveFailed.Store(key, struct{}{})
			})
		}(name, dest)
	}
}

// profileFile names one profile's waiting file.
type profileFile struct {
	profile ipn.ProfileID
	name    string
}
