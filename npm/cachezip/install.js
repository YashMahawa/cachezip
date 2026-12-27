// Puts the real program where the launcher is, which saves starting Node each
// time. Everything also works without this, so any problem is ignored.
const fs = require("fs");
const path = require("path");
if (process.platform !== "win32") {
  try {
    const exe = require.resolve(`cachezip-${process.platform}-${process.arch}/cachezip`);
    const bin = path.join(__dirname, "bin", "cachezip");
    const tmp = bin + ".new";
    fs.copyFileSync(exe, tmp);
    fs.chmodSync(tmp, 0o755);
    fs.renameSync(tmp, bin);
  } catch {}
}
