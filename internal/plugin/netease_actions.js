
// These optional exports run in Cloudy's existing NetEase plugin VM.
export async function notInterested(args) {
  return withCall(args, async (call, user) => {
    if (args.user !== user) throw fail("signIn", "账号已切换");
    const targetId = id(args.id);
    const target = { targetId, targetType: "song", newVersion: "true" };
    const scene = "songOperation";
    const options = await eapi("/api/common/resource/dislike/reason",
      { ...target, targetScene: scene }, [200], call);
    const option = (options.data?.reasonOptions || [])
      .flatMap(group => group.childOptions || [])
      .find(o => o.type === "disinterest:song" && o.reason === "不感兴趣" && String(o.id) === targetId);
    // Never fall back to dislike:song, FM trash or daily replacement.
    if (!option) throw fail("unavailable", "这首歌暂不支持反馈");
    call.assertCurrent();
    await eapi("/api/common/feed/resource/dislike", {
      ...target, dislikeScene: scene, dislikeReasonType: option.type,
      dislikeReasonId: targetId, dislikeReason: option.reason, filterResourceIds: "[]",
    }, [200], call);
    return true;
  });
}

export async function similarFM(args) {
  return withCall(args, async (call, user) => {
    if (args.user !== user) throw fail("signIn", "账号已切换");
    const seed = id(args.seed);
    const params = { mode: "SIMILAR", sourceType: "song", sourceIds: "[" + seed + "]", limit: 3 };
    if (args.unplayed?.length) params.unplaySongIds = "[" + args.unplayed.map(v => id(v)).join(",") + "]";
    const batch = await eapi("/api/v1/radio/get", params, [200], call);
    const ids = (batch.data || []).map(t => String(t.id)).filter(v => v !== seed);
    return details(ids);
  });
}

// The room service assigns FM recommendation ownership to the account
// which publishes the list. Use the same main-account session as its FM.
export async function replaceNativeFMRoom(args) {
  return withCall(args, async (call, user) => {
    if (user !== args.user) throw fail("signIn", "账号已切换");
    const l = args.list;
    if (!["ORDER_LOOP", "SINGLE_LOOP", "RANDOM"].includes(l.mode) || !/^\d+$/.test(user) || !Number.isSafeInteger(Number(user)))
      throw fail("unavailable", "Invalid native FM room");
    const display = (l.display || []).map(id);
    const modeParam = JSON.stringify({ fmRcmdUid: Number(user), heartRcmdUid: null, init: true, listMode: "FM" });
    const list = JSON.stringify({ commandType: "REPLACE", anchorSongId: "", anchorPosition: -1,
      playMode: l.mode, displayList: display,
      randomList: l.mode === "RANDOM" && l.random ? l.random.map(id) : display,
      listMode: "FM", listModeParam: modeParam });
    const versions = (l.versions || []).map(v => encodeFields({ userId: id(v.user), version: offsetOf(v.version) }, ["userId"]));
    await roomCall(call, "sync/list/command/report", { roomId: roomID(args.room),
      playlistParam: list.slice(0, -1) + ',"version":[' + versions.join(",") + "]}" });
    return true;
  });
}
