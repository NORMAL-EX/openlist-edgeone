import fs from "node:fs";
import path from "node:path";
import { createRequire } from "node:module";

const [sourceArgument = "dist/edgeone", outputArgument = "dist/openlist-edgeone.zip"] = process.argv.slice(2);
const source = path.resolve(sourceArgument);
const output = path.resolve(outputArgument);
const cliRoot = process.env.EDGEONE_CLI_ROOT;
if (!cliRoot) {
  throw new Error("EDGEONE_CLI_ROOT is required");
}

const require = createRequire(import.meta.url);
const archiver = require(path.join(cliRoot, "node_modules", "archiver"));
fs.mkdirSync(path.dirname(output), { recursive: true });

const stream = fs.createWriteStream(output);
const archive = archiver("zip", { zlib: { level: 9 } });
const completed = new Promise((resolve, reject) => {
  stream.once("close", resolve);
  stream.once("error", reject);
  archive.once("error", reject);
});
archive.pipe(stream);
archive.file(path.join(source, "edgeone.json"), { name: "edgeone.json", mode: 0o644 });
archive.file(path.join(source, ".edgeone", "cloud-functions", "api-go", "config.json"), {
  name: ".edgeone/cloud-functions/api-go/config.json",
  mode: 0o644,
});
archive.file(path.join(source, ".edgeone", "cloud-functions", "api-go", "server"), {
  name: ".edgeone/cloud-functions/api-go/server",
  mode: 0o755,
});
archive.file(path.join(source, ".edgeone", "cloud-functions", "api-node", "config.json"), {
  name: ".edgeone/cloud-functions/api-node/config.json",
  mode: 0o644,
});
archive.file(path.join(source, ".edgeone", "cloud-functions", "api-node", "index.mjs"), {
  name: ".edgeone/cloud-functions/api-node/index.mjs",
  mode: 0o644,
});
await archive.finalize();
await completed;
process.stdout.write(JSON.stringify({ output, bytes: archive.pointer() }));
