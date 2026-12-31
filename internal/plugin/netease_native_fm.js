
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
