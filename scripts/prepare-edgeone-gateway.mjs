import fs from "node:fs";
import path from "node:path";
import crypto from "node:crypto";

const repositoryRoot = path.resolve(import.meta.dirname, "..");
const outputRoot = path.resolve(process.argv[2] || path.join(repositoryRoot, "dist", "edgeone-gateway-source"));
const cliRoot = process.env.EDGEONE_CLI_ROOT;
const projectID = process.env.EDGEONE_PROJECT_ID;
const projectName = process.env.EDGEONE_PROJECT_NAME;
const secretFile = path.join(repositoryRoot, "dist", "edgeone-gateway-secret");
const secret = process.env.EDGEONE_GATEWAY_SECRET
  || (fs.existsSync(secretFile) ? fs.readFileSync(secretFile, "utf8").trim() : crypto.randomBytes(32).toString("base64url"));

if (!cliRoot) throw new Error("EDGEONE_CLI_ROOT is required");
if (!projectID) throw new Error("EDGEONE_PROJECT_ID is required");
if (!projectName) throw new Error("EDGEONE_PROJECT_NAME is required");
if (!secret || secret.length < 32) throw new Error("EDGEONE_GATEWAY_SECRET must contain at least 32 characters");
fs.mkdirSync(path.dirname(secretFile), { recursive: true });
fs.writeFileSync(secretFile, secret, { mode: 0o600 });

const templateRoot = path.join(repositoryRoot, "edgeone-gateway");
const template = fs.readFileSync(path.join(templateRoot, "cloud-functions", "__openlist_blob", "[[path]].js"), "utf8");
const placeholder = "__OPENLIST_GATEWAY_SECRET__";
if (template.split(placeholder).length !== 2) throw new Error("gateway template must contain exactly one secret placeholder");

fs.rmSync(outputRoot, { recursive: true, force: true });
const functionOutput = path.join(outputRoot, "cloud-functions", "__openlist_blob");
fs.mkdirSync(functionOutput, { recursive: true });
fs.writeFileSync(path.join(functionOutput, "[[path]].js"), template.replace(placeholder, secret));
fs.copyFileSync(path.join(templateRoot, "package.json"), path.join(outputRoot, "package.json"));
fs.copyFileSync(path.join(templateRoot, "edgeone.json"), path.join(outputRoot, "edgeone.json"));
fs.mkdirSync(path.join(outputRoot, ".edgeone"), { recursive: true });
fs.writeFileSync(
  path.join(outputRoot, ".edgeone", "project.json"),
  JSON.stringify({ Name: projectName, ProjectId: projectID }),
);

const sdkSource = path.join(cliRoot, "node_modules", "@edgeone", "pages-blob");
const sdkTarget = path.join(outputRoot, "node_modules", "@edgeone", "pages-blob");
copyDirectory(sdkSource, sdkTarget);

process.stdout.write(JSON.stringify({ outputRoot, secretFile }));

function copyDirectory(source, target) {
  fs.mkdirSync(target, { recursive: true });
  for (const entry of fs.readdirSync(source, { withFileTypes: true })) {
    const sourcePath = path.join(source, entry.name);
    const targetPath = path.join(target, entry.name);
    if (entry.isDirectory()) copyDirectory(sourcePath, targetPath);
    else if (entry.isFile()) fs.copyFileSync(sourcePath, targetPath);
  }
}
