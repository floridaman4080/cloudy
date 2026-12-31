package plugin

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"fmt"

	"github.com/nya-owo/cloudy/internal/music"
)

//go:embed netease_actions.js
var netEaseActions string

// The adapter depends on private names in the 0.1.3 bundle. Require a
// verified release AND this exact build, even if another claims its version.
func supportsSongActions(source []byte) bool {
	return fmt.Sprintf("%x", sha256.Sum256(source)) == "8914bc43f6415ca6d845e69935044f0144a53a7e77878d2c58aceffbee2dd6b2"
}

type netEaseSongs struct{ *Plugin }

func (p netEaseSongs) NotInterested(ctx context.Context, user, id string) error {
	return p.callContext(ctx, "notInterested", args{"user": user, "id": id}, nil)
}

func (p netEaseSongs) SimilarFM(ctx context.Context, user, seed string, unplayed []string) ([]music.Track, error) {
	return result[[]music.Track](ctx, p.Plugin, "similarFM", args{"user": user, "seed": seed, "unplayed": unplayed})
}

func (p netEaseSongs) ReplaceFM(ctx context.Context, user, room string, list music.RoomList) error {
	return p.callContext(ctx, "replaceNativeFMRoom", args{"user": user, "room": room, "list": list}, nil)
}
