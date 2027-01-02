package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
)

const hubReleasesURL = "https://github.com/floridaman4080/cloudy/releases/"
const hubReleaseAPI = "https://api.github.com/repos/floridaman4080/cloudy/releases?per_page=100"

var hubVersionPattern = regexp.MustCompile(`^\d+\.\d+\.\d+-hub\.\d+$`)

func hubTrialBuild() bool {
	return runtime.GOOS == "windows" && runtime.GOARCH == "amd64" && hubVersionPattern.MatchString(appVersion())
}

type hubRelease struct {
	Tag        string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name string `json:"name"`
	} `json:"assets"`
}

// An installed trial follows the published, signed hub series only. Other
// releases in the fork (including earlier unsigned portable trials) do not
// change the update channel. The highest numerical version wins.
func latestHubRelease(releases []hubRelease) (string, string) {
	var tag, version string
	for _, r := range releases {
		v, ok := strings.CutPrefix(r.Tag, "trial/")
		if !ok || r.Draft || !r.Prerelease || !hubVersionPattern.MatchString(v) {
			continue
		}
		for _, asset := range r.Assets {
			if asset.Name == "update-windows-amd64.json" && (version == "" || mygo.CompareUpdateVersions(v, version) > 0) {
				tag, version = r.Tag, v
			}
		}
	}
	return tag, version
}

type hubUpdateFeed struct{ updateFeed }

var _ mygo.UpdateSource = hubUpdateFeed{}

func (f hubUpdateFeed) Manifest(ctx context.Context, _ bool) (io.ReadCloser, error) {
	body, err := updateGet(ctx, hubReleaseAPI)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	var releases []hubRelease
	if err = json.NewDecoder(io.LimitReader(body, 8<<20)).Decode(&releases); err != nil {
		return nil, err
	}
	tag, version := latestHubRelease(releases)
	if tag == "" {
		return nil, errors.New("未找到已签名的三端试用版更新")
	}
	b, actual, err := f.updateFeed.manifest(ctx, hubReleasesURL+"download/"+tag+"/update-windows-amd64.json")
	if err != nil {
		return nil, err
	}
	if actual != version {
		return nil, errors.New("试用版更新清单的版本与发布标签不一致")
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
