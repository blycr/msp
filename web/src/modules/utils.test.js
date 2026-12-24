import { describe, expect, test } from "bun:test";
import { compareNames, dirOfAbsPath, playlistFolderKey, clampVideoAspectRatio } from "./utils.js";
import { hlsSessionIdFromUrl } from "./api.js";
import { getFolderContents } from "./folder.js";
import { computeStageQueueWindow } from "./ui/stage-queue.js";

describe("playlistFolderKey", () => {
  test("groups by shareLabel + parent dir of relPath", () => {
    const a = { shareLabel: "Movies", relPath: "Action/a.mp4" };
    const b = { shareLabel: "Movies", relPath: "Action/b.mp4" };
    const c = { shareLabel: "Movies", relPath: "Drama/c.mp4" };
    const d = { shareLabel: "TV", relPath: "Action/d.mp4" };
    expect(playlistFolderKey(a)).toBe(playlistFolderKey(b));
    expect(playlistFolderKey(a)).not.toBe(playlistFolderKey(c));
    expect(playlistFolderKey(a)).not.toBe(playlistFolderKey(d));
  });

  test("does not treat opaque id as a filesystem path", () => {
    const item = { shareLabel: "Movies", relPath: "Action/a.mp4", id: "not-a-path" };
    expect(playlistFolderKey(item)).toBe("Movies\nAction");
    expect(dirOfAbsPath(item.id)).not.toBe("Action");
  });

  test("share-root files share an empty parent dir", () => {
    const a = { shareLabel: "Movies", relPath: "a.mp4" };
    const b = { shareLabel: "Movies", relPath: "b.mp4" };
    expect(playlistFolderKey(a)).toBe(playlistFolderKey(b));
    expect(playlistFolderKey(a)).toBe("Movies\n");
  });
});

describe("getFolderContents", () => {
  test("computes nested subfolder item counts and handles slash in shareLabel", () => {
    const items = [
      { id: "1", shareLabel: "Movies/4K", name: "root.mp4", relPath: "root.mp4" },
      { id: "2", shareLabel: "Movies/4K", name: "a.mp4", relPath: "Action/a.mp4" },
      { id: "3", shareLabel: "Movies/4K", name: "b.mp4", relPath: "Action/2026/b.mp4" },
    ];
    const rootView = getFolderContents(items, null);
    expect(rootView.folders).toEqual([{ name: "Movies/4K", path: "Movies/4K", count: 3 }]);

    const shareView = getFolderContents(items, "Movies/4K");
    expect(shareView.files.map(f => f.id)).toEqual(["1"]);
    expect(shareView.folders).toEqual([{ name: "Action", path: "Movies/4K/Action", count: 2 }]);

    const subView = getFolderContents(items, "Movies/4K/Action");
    expect(subView.files.map(f => f.id)).toEqual(["2"]);
    expect(subView.folders).toEqual([{ name: "2026", path: "Movies/4K/Action/2026", count: 1 }]);
  });
});

describe("compareNames & hlsSessionIdFromUrl", () => {
  test("sorts numbered filenames naturally", () => {
    const names = ["ep10.mp4", "ep2.mp4", "ep1.mp4"];
    names.sort(compareNames);
    expect(names).toEqual(["ep1.mp4", "ep2.mp4", "ep10.mp4"]);
  });

  test("extracts HLS session id from playlist url", () => {
    expect(hlsSessionIdFromUrl("/api/hls/abc123/index.m3u8")).toBe("abc123");
    expect(hlsSessionIdFromUrl("/api/stream?id=xyz")).toBeNull();
  });
});

describe("clampVideoAspectRatio", () => {
  test("clamps extreme portrait/ultrawide ratios and defaults invalid inputs", () => {
    expect(clampVideoAspectRatio(1920, 1080)).toBe("1.7778");
    expect(clampVideoAspectRatio(1080, 1920)).toBe("0.5625");
    expect(clampVideoAspectRatio(400, 1600)).toBe("0.5625");
    expect(clampVideoAspectRatio(3000, 800)).toBe("2.3500");
    expect(clampVideoAspectRatio(0, 1080)).toBe("16 / 9");
    expect(clampVideoAspectRatio(NaN, 100)).toBe("16 / 9");
  });
});

describe("computeStageQueueWindow", () => {
  test("returns bounded window centered around current play index", () => {
    const items = Array.from({ length: 50 }, (_, i) => ({ id: String(i), name: `ep${i}` }));
    const order = items.map((_, i) => i);
    const win = computeStageQueueWindow(items, order, 10, 6);
    expect(win.map(e => e.playPos)).toEqual([8, 9, 10, 11, 12, 13]);
    expect(win.filter(e => e.isActive).map(e => e.playPos)).toEqual([10]);

    const tail = computeStageQueueWindow(items, order, 49, 5);
    expect(tail.map(e => e.playPos)).toEqual([45, 46, 47, 48, 49]);
  });

  test("returns empty array for empty playlist", () => {
    expect(computeStageQueueWindow([], [], 0, 10)).toEqual([]);
  });
});
