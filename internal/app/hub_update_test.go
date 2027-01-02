package app

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

// The trial update series is independent of ordinary fork releases and
// chooses the numerical version rather than release creation order.
func TestLatestHubRelease(t *testing.T) {
	var releases []hubRelease
	if err := json.Unmarshal([]byte(`[
	 {"tag_name":"trial/1.5.10-hub.99","draft":true,"prerelease":true,"assets":[{"name":"update-windows-amd64.json"}]},
	 {"tag_name":"trial/1.5.10-hub.11","prerelease":true,"assets":[{"name":"Cloudy.zip"}]},
	 {"tag_name":"v99.0.0","assets":[{"name":"update-windows-amd64.json"}]},
	 {"tag_name":"trial/1.5.10-hub.9","prerelease":true,"assets":[{"name":"update-windows-amd64.json"}]},
	 {"tag_name":"trial/1.5.10-hub.10","prerelease":true,"assets":[{"name":"update-windows-amd64.json"}]}
	]`), &releases); err != nil {
		t.Fatal(err)
	}
	tag, version := latestHubRelease(releases)
	if tag != "trial/1.5.10-hub.10" || version != "1.5.10-hub.10" {
		t.Fatalf("wrong hub release %s %s", tag, version)
	}
}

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
