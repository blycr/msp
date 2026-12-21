/**
 * 从扁平的 MediaItem 列表中提取文件夹树。
 */

function splitFolderPath(items, currentFolder) {
  const labels = [...new Set(items.map(i => i.shareLabel).filter(Boolean))].sort((a, b) => b.length - a.length);
  for (const label of labels) {
    if (currentFolder === label) {
      return { shareLabel: label, subPath: '' };
    }
    if (currentFolder.startsWith(label + '/')) {
      return { shareLabel: label, subPath: currentFolder.slice(label.length + 1) };
    }
  }
  const parts = currentFolder.split('/');
  return { shareLabel: parts[0], subPath: parts.slice(1).join('/') };
}

export function getFolderContents(items, currentFolder) {
  if (!currentFolder) {
    const counts = new Map();
    for (const item of items) {
      if (!item.shareLabel) continue;
      counts.set(item.shareLabel, (counts.get(item.shareLabel) || 0) + 1);
    }
    return {
      folders: [...counts.keys()].sort().map(l => ({
        name: l,
        path: l,
        count: counts.get(l) || 0,
      })),
      files: [],
    };
  }

  const { shareLabel, subPath } = splitFolderPath(items, currentFolder);
  const folderCounts = new Map();
  const files = [];

  for (const item of items) {
    if (item.shareLabel !== shareLabel) continue;
    const rel = item.relPath || item.name;
    let rest = rel;
    if (subPath) {
      if (!rel.startsWith(subPath + '/')) continue;
      rest = rel.substring(subPath.length + 1);
    }
    const slash = rest.indexOf('/');
    if (slash > 0) {
      const folderName = rest.substring(0, slash);
      folderCounts.set(folderName, (folderCounts.get(folderName) || 0) + 1);
    } else {
      files.push(item);
    }
  }

  const folders = [...folderCounts.keys()].sort().map(name => ({
    name,
    path: currentFolder + '/' + name,
    count: folderCounts.get(name) || 0,
  }));

  return { folders, files };
}
