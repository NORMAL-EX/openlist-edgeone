# OpenList on EdgeOne Makers (China)

This port runs the official OpenList Go backend in an EdgeOne Cloud Function
and persists OpenList metadata in the project's EdgeOne Blob allocation. Files
remain in the storage providers configured through OpenList; `/tmp/openlist`
is disposable runtime storage only.

The tailored entrypoint registers the drivers present in the migrated source
database: `189CloudPC`, `AList V3`, `Alias`, `Onedrive`, and `OnedriveAPP`.
Archive support is included. Offline-download integrations are intentionally
excluded because EdgeOne does not run the required persistent aria2,
qBittorrent, Transmission, or Thunder services.

## Architecture

EdgeOne's Go framework runtime does not expose project environment variables,
while the official `@edgeone/pages-blob` Node SDK receives a project-scoped
Blob deploy credential during deployment. The package therefore contains two
functions:

- a Node function at `/__openlist_blob/*`, restricted to the `database/`
  prefix and protected by a random build-only secret;
- the OpenList Go function, which calls that gateway over HTTPS.

No EdgeOne account API token is embedded in the deployment. The gateway and Go
function ship in the same package, so the stable production domain continues
to expose the gateway after OpenList replaces the initial gateway-only build.
On transient Blob failures the Go process remains online and retries database
initialization instead of exiting.

The database is a compact binary snapshot at `database/openlist.gob`. Writers
serialize through unique candidates under `database/write-queue/`; stale
candidates are removed automatically. This is suitable for personal and light
multi-user workloads, not high-write database workloads. The gateway caps the
state at 5 MiB because EdgeOne Cloud Functions limit request and response
bodies to 6 MiB. EdgeOne Blob currently allows 1 GiB total storage and 25 MiB
per object.

## First deployment

Prerequisites:

- Go 1.25 or newer, Node.js 20 or newer, PowerShell 7, and Git;
- an activated EdgeOne Makers account and a Direct Upload project in the China
  site; copy its project name, project ID, and preset production domain;
- EdgeOne CLI 1.6.28 or newer. Log in and select `China` when prompted.

Install a repository-local CLI and configure the project values (examples are
placeholders, not credentials):

```powershell
npm install --prefix .edgeone-cli edgeone@1.6.28
$env:EDGEONE_CLI_ROOT = (Resolve-Path .edgeone-cli).Path
$edgeone = Join-Path $env:EDGEONE_CLI_ROOT "node_modules/.bin/edgeone.cmd"
& $edgeone login
& $edgeone whoami

$env:EDGEONE_PROJECT_NAME = "my-openlist-edgeone"
$env:EDGEONE_PROJECT_ID = "makers-your-project-id"
```

Generate the gateway source and a random secret. The secret is written under
the ignored `dist/` directory, never to tracked source:

```powershell
node scripts/prepare-edgeone-gateway.mjs
```

For a new project, deploy `dist/edgeone-gateway-source` once to production.
This establishes a stable Blob gateway on the project's preset domain. Do not
use this bootstrap step to replace an existing production application without
an announced maintenance window.

```powershell
& $edgeone makers deploy dist/edgeone-gateway-source `
  -n $env:EDGEONE_PROJECT_NAME -e production
```

Run `edgeone makers dev` inside the generated gateway source once to create its
local `.edgeone/cloud-functions/api-node` bundle. Then build the combined
package with the stable production preset domain:

```powershell
Push-Location dist/edgeone-gateway-source
& $edgeone makers dev
# Stop the dev server after .edgeone/cloud-functions/api-node/index.mjs exists.
Pop-Location

$env:EDGEONE_GATEWAY_URL = "https://your-project.edgeone.cool"
.\scripts\build-edgeone.ps1
node scripts/package-edgeone.mjs dist/edgeone dist/openlist-edgeone.zip
```

Deploy to Preview first, verify login and all storage providers, and only then
promote the same build to Production. Subsequent builds use the gateway already
present in production and require no gateway-only maintenance step.

```powershell
& $edgeone makers deploy dist/openlist-edgeone.zip `
  -n $env:EDGEONE_PROJECT_NAME -e preview

# After verification:
& $edgeone makers deploy dist/openlist-edgeone.zip `
  -n $env:EDGEONE_PROJECT_NAME -e production
```

## Direct upload while Clash remains enabled

`upload-edgeone-direct.ps1` bypasses a Clash fake-IP/TUN default route without
disabling Clash. It discovers a non-tunnel default route, resolves the COS host
through the real adapter's DNS server, binds curl to that adapter's source IP,
and uses `--resolve` for the upload only:

```powershell
.\scripts\upload-edgeone-direct.ps1 -ZipPath dist/openlist-edgeone.zip
```

The command returns the `targetPath` accepted by
`scripts/edgeone-deploy-api.mjs create`. It does not change the routing table,
disable adapters, or use a VPS relay. `SourceAddress` and `DnsServer` can be
specified explicitly when automatic discovery is not appropriate.

## SQLite migration and administrator reset

Import an existing OpenList/AList SQLite database from a local snapshot:

```powershell
go run ./cmd/edgeone-migrate -sqlite X:\path\to\data.db
```

The importer preserves users, password hashes, storage credentials, settings,
metadata, tasks, SSH keys, shares, and optionally search records. It refuses to
overwrite a non-empty Blob database unless `-overwrite` is supplied.

Reset the migrated administrator and generate a random password:

```powershell
go run ./cmd/edgeone-admin-reset -username your-admin-name
```

Both local maintenance commands use `EDGEONE_BLOB_TOKEN`,
`EDGEONE_PROJECT_ID`, and optionally `EDGEONE_BLOB_STORE`. These credentials
are for local maintenance only and must never be committed or embedded in a
deployment.

## Platform constraints

Cloud Functions allow a 128 MiB package, 6 MiB request/response bodies, and a
maximum 120-second invocation. Large proxied transfers, WebDAV uploads, and
long offline downloads are unsuitable. Prefer OpenList direct-download links
and direct-to-provider uploads whenever a driver supports them.
