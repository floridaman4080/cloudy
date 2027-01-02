package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

const hubReleasesURL = "https://github.com/floridaman4080/cloudy/releases/"
const hubManifestURL = "https://raw.githubusercontent.com/floridaman4080/cloudy/refs/heads/hub-update-feed/update-windows-amd64.json"

var hubVersionPattern = regexp.MustCompile(`^\d+\.\d+\.\d+-hub\.\d+$`)

func hubTrialBuild() bool {
	return runtime.GOOS == "windows" && runtime.GOARCH == "amd64" && hubVersionPattern.MatchString(appVersion())
}

type hubUpdateFeed struct{ updateFeed }

var _ mygo.UpdateSource = hubUpdateFeed{}

func (f hubUpdateFeed) Manifest(ctx context.Context, _ bool) (io.ReadCloser, error) {
	// Publish a stable manifest on a dedicated branch after the signed
	// archive is uploaded. This avoids the anonymous Releases API limit.
	url := hubManifestURL + "?check=" + strconv.FormatInt(time.Now().Unix(), 10)
	b, version, err := f.updateFeed.manifest(ctx, url)
	if err != nil {
		return nil, err
	}
	if !hubVersionPattern.MatchString(version) {
		return nil, errors.New("更新清单不属于三端试用版")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (f hubUpdateFeed) Open(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || !strings.HasPrefix(u.Path, "/floridaman4080/cloudy/releases/download/trial/") {
		return nil, errors.New("试用版更新文件地址无效")
	}
	// The build tool may escape the slash in the release tag. GitHub's
	// browser download URL uses the actual slash between trial and version.
	u.RawPath = ""
	return f.updateFeed.Open(ctx, u.String())
}
