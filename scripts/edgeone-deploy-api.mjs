import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { createRequire } from "node:module";

const apiURL = "https://pages-api.cloud.tencent.com/v1";
const projectID = process.env.EDGEONE_PROJECT_ID;
if (!projectID) {
  throw new Error("EDGEONE_PROJECT_ID is required");
}

function readLoginToken() {
  const directory = process.env.EDGEONE_STATE_DIR || path.join(os.homedir(), ".edgeone");
  for (const name of fs.readdirSync(directory)) {
    try {
      const item = JSON.parse(fs.readFileSync(path.join(directory, name), "utf8"));
      if (item.key === "eo_token") {
        const token = typeof item.value === "string" ? item.value : item.value?.Token;
        if (typeof token === "string" && token !== "") {
          return token;
        }
      }
    } catch {
      // Ignore unrelated EdgeOne CLI state files.
    }
  }
  throw new Error("EdgeOne CLI login token was not found; run `edgeone login` first");
}

async function callAPI(action, data = {}) {
  const response = await fetch(apiURL, {
    method: "POST",
    headers: {
      Authorization: `Bearer ${readLoginToken()}`,
      "Content-Type": "application/json",
    },
    body: JSON.stringify({ Action: action, ...data }),
  });
  const body = await response.json();
  if (!response.ok || body.Code !== 0) {
    const message = body?.Data?.Response?.Error?.Message || body.Message || response.statusText;
    throw new Error(`${action} failed: ${message}`);
  }
  return body.Data.Response;
}

async function prepareUpload(zipName) {
  if (!zipName || path.basename(zipName) !== zipName) {
    throw new Error("prepare requires a ZIP base name");
  }
  const token = await callAPI("DescribePagesCosTempToken", { ProjectId: projectID });
  const credentials = token.Credentials;
  const cliRoot = process.env.EDGEONE_CLI_ROOT;
  if (!cliRoot) {
    throw new Error("EDGEONE_CLI_ROOT is required");
  }
  const require = createRequire(import.meta.url);
  const COS = require(path.join(cliRoot, "node_modules", "cos-nodejs-sdk-v5"));
  const cos = new COS({
    SecretId: credentials.TmpSecretId,
    SecretKey: credentials.TmpSecretKey,
    SecurityToken: credentials.Token,
  });
  const key = `${token.TargetPath}/${zipName}`;
  const uploadURL = await new Promise((resolve, reject) => {
    cos.getObjectUrl(
      {
        Bucket: token.Bucket,
        Region: token.Region,
        Key: key,
        Method: "PUT",
        Sign: true,
        Expires: 1800,
      },
      (error, data) => (error ? reject(error) : resolve(data.Url)),
    );
  });
  return { uploadURL, targetPath: key };
}

async function createDeployment(targetPath, environment = "Preview") {
  if (!targetPath) {
    throw new Error("create requires a COS target path");
  }
  const result = await callAPI("CreatePagesDeployment", {
    ProjectId: projectID,
    ViaMeta: "Upload",
    Provider: "Upload",
    Env: environment,
    DistType: "Zip",
    TempBucketPath: targetPath,
    BuildFrom: "CLI",
  });
  return { deploymentID: result.DeploymentId };
}

async function deploymentStatus(deploymentID) {
  const result = await callAPI("DescribePagesDeployments", {
    ProjectId: projectID,
    Offset: 0,
    Limit: 50,
    OrderBy: "CreatedOn",
    Order: "Desc",
  });
  const deployment = result.Deployments?.find((item) => item.DeploymentId === deploymentID);
  if (!deployment) {
    throw new Error(`deployment ${deploymentID} was not found`);
  }
  return {
    deploymentID,
    status: deployment.Status,
    previewURL: deployment.PreviewUrl,
  };
}

async function projectStatus() {
  const result = await callAPI("DescribePagesProjects", {
    Offset: 0,
    Limit: 100,
  });
  const project = result.Projects?.find((item) => item.ProjectId === projectID);
  if (!project) {
    throw new Error(`project ${projectID} was not found`);
  }
  return {
    projectID,
    name: project.Name,
    presetDomain: project.PresetDomain,
    productionURL: project.ProductionUrl,
    productionDeploymentID: project.ProductionDeploymentId,
  };
}

async function previewAccess(previewURL) {
  const hostname = new URL(previewURL).hostname;
  const result = await callAPI("DescribePagesEncipherToken", { Text: hostname });
  return {
    url: `${previewURL}?eo_token=${encodeURIComponent(result.Token)}&eo_time=${encodeURIComponent(result.Timestamp)}`,
  };
}

const [command, argument] = process.argv.slice(2);
let result;
if (command === "prepare") {
  result = await prepareUpload(argument);
} else if (command === "create") {
  result = await createDeployment(argument);
} else if (command === "create-production") {
  result = await createDeployment(argument, "Production");
} else if (command === "status") {
  result = await deploymentStatus(argument);
} else if (command === "preview-access") {
  result = await previewAccess(argument);
} else if (command === "project") {
  result = await projectStatus();
} else {
  throw new Error("usage: edgeone-deploy-api.mjs <prepare|create|create-production|status|preview-access|project> <argument>");
}
process.stdout.write(JSON.stringify(result));
