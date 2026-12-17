import { realpathSync, statSync } from "node:fs";
import { realpath } from "node:fs/promises";
import { basename, dirname, isAbsolute, join, relative, resolve, sep } from "node:path";
import transferFS from "@sessionbus/kit/sdk/js/transfer-filesystem.js";

const { FilesystemTransferExecutor } = transferFS;

// Keep a changed root disabled for this peer, even if the config flips back.
// Check synchronously before submitting a binding, and again at prepare/commit.
export function pinWorkspace(initial, current) {
  if (!isAbsolute(initial)) throw new Error("transfer workspace unavailable");
  const root = realpathSync(initial);
  const identity = statSync(root, { bigint: true });
  let valid = identity.isDirectory();
  return () => {
    try {
      if (valid && current() === initial && realpathSync(initial) === root) {
        const now = statSync(root, { bigint: true });
        if (now.dev === identity.dev && now.ino === identity.ino) return initial;
      }
    } catch {
      // Do not leak local path details to the caller.
    }
    valid = false;
    throw new Error("transfer workspace changed; restart peer");
  };
}

function inside(root, file) {
  const rel = relative(root, file);
  return rel !== "" && rel !== ".." && !rel.startsWith(`..${sep}`) && !isAbsolute(rel);
}

async function scopedPath(workspace, path, source) {
  const rootPath = workspace();
  if (typeof rootPath !== "string" || !isAbsolute(rootPath)) throw new Error("transfer workspace unavailable");
  if (!path || path.includes("\0") || path.endsWith(sep) || [".", ".."].includes(basename(path))) {
    throw new Error("invalid transfer path");
  }
  const root = await realpath(rootPath);
  const candidate = resolve(rootPath, path);
  if (!inside(rootPath, candidate) && !inside(root, candidate)) throw new Error("transfer path outside workspace");
  const actual = source ? await realpath(candidate) : join(await realpath(dirname(candidate)), basename(candidate));
  if (!inside(root, actual)) throw new Error("transfer path outside workspace");
  return actual;
}

export function workspaceTransferExecutor(workspace) {
  const fs = new FilesystemTransferExecutor();
  return {
    async openTransferSource(signal, path) {
      return fs.openTransferSource(signal, await scopedPath(workspace, path, true));
    },
    async openTransferDestination(signal, path, overwrite) {
      if (overwrite) throw new Error("OpenClaw transfers do not overwrite");
      const destination = await scopedPath(workspace, path, false);
      const file = await fs.openTransferDestination(signal, destination, false);
      return {
        ...file,
        async commit() {
          try {
            if (destination !== await scopedPath(workspace, path, false)) throw new Error("transfer destination changed");
          } catch (error) {
            return { published: false, error };
          }
          return file.commit();
        },
      };
    },
  };
}
