package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Check the fixed update branch instead of the rate-limited releases API.
func TestHubManifestUsesFixedFeed(t *testing.T) {
	old := updateClient
	defer func() { updateClient = old }()
	for _, version := range []string{"1.5.10-hub.6", "1.5.10"} {
		updateClient = &http.Client{Transport: hubManifestTransport(func(r *http.Request) (*http.Response, error) {
			if !strings.HasPrefix(r.URL.String(), hubManifestURL+"?check=") {
				t.Fatalf("wrong manifest endpoint %s", r.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"version":"` + version + `"}`))}, nil
		})}
		b, err := (hubUpdateFeed{}).Manifest(t.Context(), true)
		if version == "1.5.10-hub.6" {
			if err != nil {
				t.Fatal(err)
			}
			b.Close()
		} else if err == nil {
			b.Close()
			t.Fatal("ordinary release accepted")
		}
	}
}

type hubManifestTransport func(*http.Request) (*http.Response, error)

func (f hubManifestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The download leaves the company hub running. After its file arrives, the
// hub is stopped before installation and restarted even if verification fails.
func TestInstallTrialRestartsHub(t *testing.T) {
	for _, fail := range []bool{false, true} {
		paused, resumed := 0, 0
		install := func(ctx context.Context, progress func(int64, int64)) error {
			progress(10, 100)
			if paused != 0 {
				t.Fatal("hub stopped during network download")
			}
			progress(100, 100)
			progress(100, 100)
			if paused != 1 {
				t.Fatal("hub not stopped exactly once before file replacement")
			}
			if fail {
				return errors.New("signature rejected")
			}
			return ctx.Err()
		}
		ok, err := installTrialWithHub(install, func() (func() error, error) { paused++; return func() error { resumed++; return nil }, nil }, nil)
		if ok == fail || (err != nil) != fail || resumed != 1 {
			t.Fatalf("installed=%v err=%v resumed=%d", ok, err, resumed)
		}
	}
}

// If local shutdown fails the updater is canceled before it can replace the
// running hub's files, and a stopped service can still be recovered.
func TestInstallTrialCancelsOnHubStopFailure(t *testing.T) {
	resumed := false
	install := func(ctx context.Context, p func(int64, int64)) error { p(100, 100); return ctx.Err() }
	ok, err := installTrialWithHub(install, func() (func() error, error) {
		return func() error { resumed = true; return nil }, errors.New("stop failed")
	}, nil)
	if ok || err == nil || !resumed {
		t.Fatal("failed hub stop did not abort installation and resume service")
	}
}
