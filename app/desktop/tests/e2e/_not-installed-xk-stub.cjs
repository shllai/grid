const childProcess = require("node:child_process");
const fs = require("node:fs");
const { promisify } = require("node:util");

const originalExecFile = childProcess.execFile;
const originalExistsSync = fs.existsSync;

fs.existsSync = (path) => {
  if (typeof path === "string" && /\/bin\/grid$/.test(path)) {
    return false;
  }
  return originalExistsSync(path);
};

function notFoundError() {
  const err = new Error("spawn grid ENOENT");
  err.code = "ENOENT";
  return err;
}

const execFileStub = (file, args, options, callback) => {
  if (file !== "grid") return originalExecFile(file, args, options, callback);
  const cb = typeof options === "function" ? options : callback;
  queueMicrotask(() => cb(notFoundError(), "", ""));
};

execFileStub[promisify.custom] = (file, args, options) => {
  if (file !== "grid") return promisify(originalExecFile)(file, args, options);
  return Promise.reject(notFoundError());
};

childProcess.execFile = execFileStub;
