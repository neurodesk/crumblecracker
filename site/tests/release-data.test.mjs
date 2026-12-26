import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { copyFile, mkdir, mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import test from "node:test";

const exec = promisify(execFile);

for (const includeShell of [false, true]) {
  test(`release refresh accepts desktop releases${includeShell ? " and ignores legacy shell assets" : " without a shell asset"}`, async (t) => {
    const root = await mkdtemp(join(tmpdir(), "desktop-release-"));
    t.after(() => rm(root, { recursive: true, force: true }));
    await mkdir(join(root, "scripts"));
    await mkdir(join(root, "app"));
    const script = join(root, "scripts/update-release.mjs");
    await copyFile(new URL("../scripts/update-release.mjs", import.meta.url), script);
    const products = ["NeurodeskAppX", "SquadVM", ...(includeShell ? ["vmsh"] : [])];
    const latest = {
      tag_name: "v1.0.0",
      html_url: "https://github.com/neurodesk/crumblecracker/releases/tag/v1.0.0",
      assets: products.flatMap((product) => ["amd64", "arm64"].map((arch) => ({
        name: `${product}_v1.0.0_linux_${arch}`,
        size: 1024,
        browser_download_url: `https://github.com/neurodesk/crumblecracker/releases/download/v1.0.0/${product}_v1.0.0_linux_${arch}`,
      }))),
    };
    const preload = 'globalThis.fetch = async (url) => { if (url !== "https://api.github.com/repos/neurodesk/crumblecracker/releases/latest") throw new Error("unexpected url: " + url); return Response.json(JSON.parse(process.env.MOCK_LATEST)); };';
    const env = { ...process.env, MOCK_LATEST: JSON.stringify(latest) };
    delete env.GITHUB_REPOSITORY;
    await exec(process.execPath, ["--import", `data:text/javascript,${encodeURIComponent(preload)}`, script], { env });
    const actual = JSON.parse(await readFile(join(root, "app/release-data.json"), "utf8"));
    assert.deepEqual(actual.assets.map((asset) => asset.product), ["NeurodeskAppX", "NeurodeskAppX", "SquadVM", "SquadVM"]);
    for (const product of ["NeurodeskAppX", "SquadVM"]) {
      const assets = actual.assets.filter((asset) => asset.product === product);
      assert.deepEqual(assets.map((asset) => asset.arch), ["x64", "ARM64"]);
      assert.ok(assets[0].url.endsWith("linux_amd64"));
      assert.ok(assets[1].url.endsWith("linux_arm64"));
    }
    assert.equal(actual.tag, latest.tag_name);
    assert.equal(actual.checksums, latest.html_url);
  });
}

test("release refresh honors GITHUB_REPOSITORY for forks", async (t) => {
  const root = await mkdtemp(join(tmpdir(), "desktop-release-fork-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  await mkdir(join(root, "scripts"));
  await mkdir(join(root, "app"));
  const script = join(root, "scripts/update-release.mjs");
  await copyFile(new URL("../scripts/update-release.mjs", import.meta.url), script);
  const forkRepo = "example-fork/crumblecracker";
  const latest = {
    tag_name: "v1.0.0",
    html_url: `https://github.com/${forkRepo}/releases/tag/v1.0.0`,
    assets: ["NeurodeskAppX", "SquadVM"].map((product) => ({
      name: `${product}_v1.0.0_linux_amd64`,
      size: 1024,
      browser_download_url: `https://github.com/${forkRepo}/releases/download/v1.0.0/${product}_v1.0.0_linux_amd64`,
    })),
  };
  const preload = 'globalThis.fetch = async (url) => { if (url !== "https://api.github.com/repos/example-fork/crumblecracker/releases/latest") throw new Error("unexpected url: " + url); return Response.json(JSON.parse(process.env.MOCK_LATEST)); };';
  const env = { ...process.env, GITHUB_REPOSITORY: forkRepo, MOCK_LATEST: JSON.stringify(latest) };
  await exec(process.execPath, ["--import", `data:text/javascript,${encodeURIComponent(preload)}`, script], { env });
  const actual = JSON.parse(await readFile(join(root, "app/release-data.json"), "utf8"));
  assert.equal(actual.tag, "v1.0.0");
  assert.equal(actual.releaseUrl, latest.html_url);
  assert.equal(actual.checksums, latest.html_url);
});
