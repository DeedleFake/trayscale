package tsutil

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"tailscale.com/ipn"
)

func TestStop(t *testing.T) {
	l := listenLocalAPI(t)
	got := make(chan ipn.MaskedPrefs, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/localapi/v0/prefs" {
			http.NotFound(w, r)
			return
		}
		var edit ipn.MaskedPrefs
		if err := json.UnmarshalRead(r.Body, &edit); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		got <- edit
		_ = json.MarshalWrite(w, ipn.Prefs{})
	})}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()

	require.NoError(t, Stop(t.Context()))
	edit := <-got
	require.True(t, edit.WantRunningSet)
	require.False(t, edit.WantRunning)
}

func TestStart(t *testing.T) {
	sendState := func(w http.ResponseWriter, s ipn.State) {
		_ = json.MarshalWrite(w, ipn.Notify{State: &s})
		w.(http.Flusher).Flush()
	}

	t.Run("waits through Starting to Running", func(t *testing.T) {
		l := listenLocalAPI(t)
		edited := make(chan ipn.MaskedPrefs, 1)
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/localapi/v0/watch-ipn-bus":
				sendState(w, ipn.Stopped)
				select {
				case <-r.Context().Done():
				case <-edited:
					sendState(w, ipn.Starting)
					sendState(w, ipn.Running)
					<-r.Context().Done()
				}
			case "/localapi/v0/prefs":
				var edit ipn.MaskedPrefs
				if err := json.UnmarshalRead(r.Body, &edit); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				_ = json.MarshalWrite(w, ipn.Prefs{})
				edited <- edit
			default:
				http.NotFound(w, r)
			}
		})}
		go func() { _ = srv.Serve(l) }()
		defer srv.Close()

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		require.NoError(t, Start(ctx))
	})

	for _, state := range []ipn.State{ipn.Running, ipn.NeedsLogin, ipn.NeedsMachineAuth} {
		t.Run("returns on "+state.String(), func(t *testing.T) {
			l := listenLocalAPI(t)
			srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/localapi/v0/watch-ipn-bus":
					sendState(w, state)
					<-r.Context().Done()
				case "/localapi/v0/prefs":
					_ = json.MarshalWrite(w, ipn.Prefs{})
				default:
					http.NotFound(w, r)
				}
			})}
			go func() { _ = srv.Serve(l) }()
			defer srv.Close()

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			require.NoError(t, Start(ctx))
		})
	}

	t.Run("returns on Stopped after Starting", func(t *testing.T) {
		l := listenLocalAPI(t)
		edited := make(chan struct{}, 1)
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/localapi/v0/watch-ipn-bus":
				sendState(w, ipn.Stopped)
				select {
				case <-r.Context().Done():
				case <-edited:
					sendState(w, ipn.Starting)
					sendState(w, ipn.Stopped)
					<-r.Context().Done()
				}
			case "/localapi/v0/prefs":
				_ = json.MarshalWrite(w, ipn.Prefs{})
				edited <- struct{}{}
			default:
				http.NotFound(w, r)
			}
		})}
		go func() { _ = srv.Serve(l) }()
		defer srv.Close()

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		require.NoError(t, Start(ctx))
	})

	t.Run("returns backend ErrMessage", func(t *testing.T) {
		l := listenLocalAPI(t)
		edited := make(chan struct{}, 1)
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/localapi/v0/watch-ipn-bus":
				sendState(w, ipn.Stopped)
				select {
				case <-r.Context().Done():
				case <-edited:
					msg := "backend failed"
					_ = json.MarshalWrite(w, ipn.Notify{ErrMessage: &msg})
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				}
			case "/localapi/v0/prefs":
				_ = json.MarshalWrite(w, ipn.Prefs{})
				edited <- struct{}{}
			default:
				http.NotFound(w, r)
			}
		})}
		go func() { _ = srv.Serve(l) }()
		defer srv.Close()

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		require.ErrorContains(t, Start(ctx), "backend failed")
	})

	t.Run("returns EditPrefs error immediately", func(t *testing.T) {
		l := listenLocalAPI(t)
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/localapi/v0/watch-ipn-bus":
				sendState(w, ipn.Stopped)
				<-r.Context().Done()
			case "/localapi/v0/prefs":
				http.Error(w, "access denied", http.StatusForbidden)
			default:
				http.NotFound(w, r)
			}
		})}
		go func() { _ = srv.Serve(l) }()
		defer srv.Close()

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		require.ErrorContains(t, Start(ctx), "access denied")
	})
}
