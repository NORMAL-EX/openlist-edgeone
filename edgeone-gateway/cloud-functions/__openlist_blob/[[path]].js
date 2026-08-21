import { getStore, PreconditionFailedError } from "@edgeone/pages-blob";

const gatewaySecret = "__OPENLIST_GATEWAY_SECRET__";
const databasePrefix = "database/";
const maximumBodySize = 6 << 20;

function json(body, status = 200) {
  return Response.json(body, {
    status,
    headers: { "Cache-Control": "no-store" },
  });
}

function equalSecret(candidate) {
  if (candidate.length !== gatewaySecret.length) return false;
  let difference = 0;
  for (let index = 0; index < candidate.length; index += 1) {
    difference |= candidate.charCodeAt(index) ^ gatewaySecret.charCodeAt(index);
  }
  return difference === 0;
}

function authorize(request) {
  const authorization = request.headers.get("Authorization") || "";
  return authorization.startsWith("Bearer ") && equalSecret(authorization.slice(7));
}

function validatedKey(url, name) {
  const key = url.searchParams.get(name) || "";
  if (!key.startsWith(databasePrefix) || key.includes("\0") || new TextEncoder().encode(key).length > 600) {
    throw new RequestError(`invalid ${name}`);
  }
  return key;
}

class RequestError extends Error {}

function metadataHeader(metadata, name) {
  const headers = metadata?.headers || {};
  return headers[name] || headers[name.toLowerCase()] || "";
}

export default async function onRequest({ request }) {
  if (!authorize(request)) return json({ error: "unauthorized" }, 401);

  const url = new URL(request.url);
  const operation = url.pathname.replace(/^\/?__openlist_blob\/?/, "");
  const store = getStore({ name: "openlist", consistency: "strong" });

  try {
    if (operation === "health" && request.method === "GET") {
      return json({ ok: true });
    }

    if (operation === "object") {
      const key = validatedKey(url, "key");
      if (request.method === "GET") {
        const [body, metadata] = await Promise.all([
          store.get(key, { type: "arrayBuffer", consistency: "strong" }),
          store.getMetadata(key, { consistency: "strong" }),
        ]);
        if (body == null || metadata == null) return new Response(null, { status: 404 });
        const headers = new Headers({
          "Cache-Control": "no-store",
          "Content-Type": metadata.contentType || "application/octet-stream",
        });
        if (metadata.etag) headers.set("ETag", metadata.etag);
        const modified = metadataHeader(metadata, "last-modified");
        if (modified) headers.set("Last-Modified", modified);
        return new Response(body, { status: 200, headers });
      }

      if (request.method === "PUT") {
        if (url.searchParams.has("if_match")) return json({ error: "if_match is unsupported" }, 400);
        const declaredLength = Number(request.headers.get("Content-Length") || 0);
        if (declaredLength > maximumBodySize) return json({ error: "object is too large" }, 413);
        const body = await request.arrayBuffer();
        if (body.byteLength > maximumBodySize) return json({ error: "object is too large" }, 413);
        await store.set(key, body, {
          onlyIfNew: url.searchParams.get("only_if_new") === "1",
          cacheControl: null,
        });
        return new Response(null, { status: 204, headers: { "Cache-Control": "no-store" } });
      }

      if (request.method === "DELETE") {
        await store.delete(key);
        return new Response(null, { status: 204, headers: { "Cache-Control": "no-store" } });
      }
    }

    if (operation === "list" && request.method === "GET") {
      const prefix = validatedKey(url, "prefix");
      const listed = await store.list({ prefix, consistency: "strong" });
      const objects = await Promise.all(listed.blobs.map(async (blob) => {
        const metadata = await store.getMetadata(blob.key, { consistency: "strong" });
        if (metadata == null) return null;
        const lastModified = metadataHeader(metadata, "last-modified");
        if (!lastModified) throw new Error(`missing last-modified metadata for ${blob.key}`);
        return {
          key: blob.key,
          etag: blob.etag || metadata.etag || "",
          lastModified: new Date(lastModified).toISOString(),
          size: Number(metadataHeader(metadata, "content-length") || 0),
        };
      }));
      return json({ serverTime: new Date().toISOString(), objects: objects.filter(Boolean) });
    }

    return json({ error: "not found" }, 404);
  } catch (error) {
    if (error instanceof RequestError) return json({ error: error.message }, 400);
    if (error instanceof PreconditionFailedError) return json({ error: "precondition failed" }, 412);
    return json({
      error: error instanceof Error ? error.name : "UnknownError",
      message: error instanceof Error ? error.message : String(error),
    }, 502);
  }
}
