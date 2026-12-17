import { copyFileSync, existsSync, lstatSync, mkdirSync, readFileSync, readlinkSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { createHash, createPublicKey, verify } from "node:crypto";
import { execFileSync } from "node:child_process";
import { parseArgs } from "node:util";
import { binaryPath } from "mygo-cli";
import { root, syncVersion } from "./release-version.mjs";
import { notices } from "./release-notices.mjs";

/** 对文件或源码状态计算 SHA256，写入候选包的可追溯信息。 */
export function sha256(value) {
  return createHash("sha256").update(value).digest("hex");
}

/** 记录当前提交、标签及未提交内容指纹；只记录摘要，不导出源码或凭据。 */
export function sourceState(directory = root) {
  const git = (...args) => execFileSync("git", args, { cwd: directory, maxBuffer: 64 * 1024 * 1024 });
  const status = git("status", "--porcelain=v1", "-z", "--untracked-files=all").toString();
  const untracked = git("ls-files", "--others", "--exclude-standard", "-z").toString().split("\0").filter(Boolean).sort().map((path) => {
    const file = join(directory, path);
    return { path, sha256: sha256(lstatSync(file).isSymbolicLink() ? readlinkSync(file) : readFileSync(file)) };
  });
  return {
    commit: git("rev-parse", "HEAD").toString().trim(),
    tags: git("tag", "--points-at", "HEAD").toString().trim().split("\n").filter(Boolean).sort(),
    dirty: status.length > 0,
    status: status.split("\0").filter(Boolean),
    trackedDiffSHA256: sha256(git("diff", "--binary", "HEAD", "--")),
    untracked,
  };
}

/** 枚举可交付文件，按相对路径稳定排序；App 目录通过 ZIP 记录整体摘要。 */
export function checksums(directory) {
  return readdirSync(directory, { withFileTypes: true }).filter((entry) => entry.isFile() && entry.name !== "SHA256SUMS").map((entry) => `${sha256(readFileSync(join(directory, entry.name)))}  ${entry.name}`).sort().join("\n") + "\n";
}

/** 验证 MyGo 更新包的大小与 Ed25519 签名，确保候选文件可由内置公钥接受。 */
export function verifyUpdate(directory, manifestName, publicKey) {
  const manifest = JSON.parse(readFileSync(join(directory, manifestName), "utf8"));
  const filename = new URL(manifest.url).pathname.split("/").pop();
  const archive = readFileSync(join(directory, filename));
  if (archive.length !== manifest.size) throw new Error("更新包大小与清单不匹配");
  const key = createPublicKey({ key: Buffer.concat([Buffer.from("302a300506032b6570032100", "hex"), Buffer.from(publicKey.trim(), "base64")]), format: "der", type: "spki" });
  if (!verify(null, createHash("sha256").update(archive).digest(), key, Buffer.from(manifest.signature, "base64"))) throw new Error("更新包签名与应用公钥不匹配");
  return filename;
}

/** 构建一个指定平台的候选版本，拒绝覆盖已有候选包。 */
function prepareRelease() {
  const { values } = parseArgs({ options: { notes: { type: "string" }, platform: { type: "string", default: process.platform === "win32" ? "windows/amd64" : `darwin/${process.arch === "x64" ? "amd64" : process.arch}` }, "allow-dirty": { type: "boolean", default: false }, help: { type: "boolean", default: false } } });
  if (values.help) {
    console.log("npm run release:prepare -- --notes <release-notes.md> [--platform darwin/arm64|darwin/amd64|windows/amd64] [--allow-dirty]");
    return;
  }
  const windows = values.platform === "windows/amd64";
  if (!windows && !/^darwin\/(arm64|amd64)$/.test(values.platform)) throw new Error("支持 darwin/arm64、darwin/amd64 和 windows/amd64");
  if (!windows && process.platform !== "darwin") throw new Error("App 签名和 DMG 打包必须在 macOS 上执行");
  if (!values.notes) throw new Error("请通过 --notes 提供主 agent 确认的发布说明");
  const notes = readFileSync(resolve(root, values.notes));
  if (!notes.toString().trim()) throw new Error("发布说明不能为空");
  const version = syncVersion(true);
  const expectedNotices = notices();
  if (readFileSync(join(root, "THIRD_PARTY_NOTICES.txt"), "utf8").replaceAll("\r\n", "\n") !== expectedNotices) throw new Error("第三方许可清单不同步；请运行 npm run licenses:generate");
  const source = sourceState();
  if (source.dirty && !values["allow-dirty"]) throw new Error("工作树有未提交改动；本地验收可显式传入 --allow-dirty，源码状态将记入候选包");
  // 额外链接参数或验收标签会改变正式包内容；候选命令保持当前 MyGo 的生产默认值。
  for (const key of ["GOFLAGS", "MYGO_LDFLAGS", "MYGO_INSPECTOR", "MYGO_AUTOMATION", "MYGO_CLI_BINARY"]) {
    if (process.env[key]) throw new Error(`请清除 ${key} 后再准备候选包`);
  }
  const platform = values.platform.replace("/", "-");
  const candidate = join(root, "build/release", version, platform);
  if (existsSync(candidate)) throw new Error(`候选目录已存在，不覆盖：${candidate}`);
  mkdirSync(join(root, "build/release", version), { recursive: true });
  // MyGo 自身会原子替换平台目录；输入文件放在独立目录，不污染 App 的资源来源。
  const inputs = join(root, "build/release", version, `.inputs-${platform}`);
  mkdirSync(inputs);
  const metadataFile = join(inputs, "release-metadata.json");
  const metadata = {
    version, platform: values.platform, createdAt: new Date().toISOString(), source,
    sourceStateSHA256: sha256(JSON.stringify(source)),
    expectedTag: `v${version}`, notesSHA256: sha256(notes),
    packageLockSHA256: sha256(readFileSync(join(root, "package-lock.json"))),
    licenseSHA256: sha256(readFileSync(join(root, "LICENSE"))),
    thirdPartyNoticesSHA256: sha256(expectedNotices),
    tools: { node: process.version, go: execFileSync("go", ["version"], { encoding: "utf8" }).trim(), mygo: JSON.parse(readFileSync(join(root, "node_modules/mygo-cli/package.json"))).version },
  };
  writeFileSync(metadataFile, JSON.stringify(metadata, null, 2) + "\n");
  execFileSync(binaryPath(), ["build", "-platform", values.platform, "-o", relative(root, join(root, "build/release", version))], {
    cwd: root, stdio: "inherit", env: { ...process.env, VELA_RELEASE_METADATA: metadataFile },
  });
  if (JSON.stringify(sourceState()) !== JSON.stringify(source)) throw new Error("构建期间源码发生变化；此候选包不可用于发布，请重新准备");
  // 发布候选必须带签名更新清单，缺少签名密钥不能交付无法后续升级的候选。
  const updateManifest = `update-${platform}.json`;
  if (!existsSync(join(candidate, updateManifest))) throw new Error("缺少签名更新清单，请配置更新私钥后重新构建");
  const updateArchive = verifyUpdate(candidate, updateManifest, readFileSync(join(root, "config/update-public-key.txt"), "utf8"));
  const artifacts = windows
    ? verifyWindowsCandidate(candidate, version, metadataFile)
    : verifyMacCandidate(candidate, version, values.platform.split("/")[1], metadataFile);
  copyFileSync(metadataFile, join(candidate, "release-metadata.json"));
  writeFileSync(join(candidate, "RELEASE_NOTES.md"), notes);
  writeFileSync(join(candidate, "release-manifest.json"), JSON.stringify({ ...metadata, ...artifacts, updateManifest, updateArchive }, null, 2) + "\n");
  writeFileSync(join(candidate, "SHA256SUMS"), checksums(candidate));
  rmSync(inputs, { recursive: true });
  console.log(`本地候选包已准备：${candidate}\n源码：${source.commit}${source.dirty ? " (dirty)" : ""}\nSHA256SUMS 已生成；未执行外部发布。`);
}

/** 校验候选内的许可和构建元数据，确保与构建输入完全一致。 */
function verifyResources(resources, metadataFile) {
  for (const file of ["LICENSE", "THIRD_PARTY_NOTICES.txt"]) {
    if (!readFileSync(join(resources, file)).equals(readFileSync(join(root, file)))) throw new Error(`应用中的许可文件不匹配：${file}`);
  }
  if (!readFileSync(join(resources, "release-metadata.json")).equals(readFileSync(metadataFile))) throw new Error("应用缺少匹配的源码元数据");
}

/** 验证原有 macOS 签名、版本和资源并归档 App。 */
function verifyMacCandidate(candidate, version, arch, metadataFile) {
  const app = join(candidate, "Vela.app");
  const dmg = `vela-${version}-${arch}.dmg`;
  if (!existsSync(join(candidate, dmg))) throw new Error(`MyGo 没有生成预期 DMG：${dmg}`);
  verifyResources(join(app, "Contents/Resources"), metadataFile);
  for (const file of ["LICENSE", "THIRD_PARTY_NOTICES.txt"]) {
    copyFileSync(join(root, file), join(candidate, file));
  }
  const bundleVersion = execFileSync("/usr/libexec/PlistBuddy", ["-c", "Print :CFBundleShortVersionString", join(app, "Contents/Info.plist")], { encoding: "utf8" }).trim();
  if (bundleVersion !== version) throw new Error(`App 版本不一致：${bundleVersion}`);
  execFileSync("codesign", ["--verify", "--deep", "--strict", app], { stdio: "inherit" });
  const goBuildInfo = execFileSync("go", ["version", "-m", join(app, "Contents/MacOS/Vela")], { encoding: "utf8" });
  const archive = `vela-${version}-${arch}.app.zip`;
  execFileSync("ditto", ["-c", "-k", "--sequesterRsrc", "--keepParent", app, join(candidate, archive)], { stdio: "inherit" });
  return { app: "Vela.app", archive, dmg, bundleVersion, goBuildInfo, signing: "MyGo config: ad hoc by default; no notarization configured" };
}

/** 检查 Windows 安装器、应用资源和二进制目标，记录 Authenticode 签名配置。 */
function verifyWindowsCandidate(candidate, version, metadataFile) {
  const app = "Vela.exe";
  const installer = `vela-setup-${version}-amd64.exe`;
  if (!existsSync(join(candidate, installer))) throw new Error(`MyGo 没有生成预期安装器：${installer}。请检查 NSIS 是否可用。`);
  verifyResources(candidate, metadataFile);
  const goBuildInfo = execFileSync("go", ["version", "-m", join(candidate, app)], { encoding: "utf8" });
  if (!/GOOS=windows\s/.test(goBuildInfo) || !/GOARCH=amd64\s/.test(goBuildInfo)) throw new Error("Windows 应用构建目标不一致");
  if (process.platform === "win32" && process.env.VELA_WINDOWS_SIGN_COMMAND) {
    for (const file of [app, installer]) {
      execFileSync("powershell.exe", ["-NoProfile", "-NonInteractive", "-Command",
        "if ((Get-AuthenticodeSignature -LiteralPath $env:VELA_VERIFY_PE).Status -ne 'Valid') { exit 1 }"],
      { env: { ...process.env, VELA_VERIFY_PE: join(candidate, file) }, stdio: "inherit" });
    }
  }
  return { app, installer, goBuildInfo, signing: process.env.VELA_WINDOWS_SIGN_COMMAND ? "Authenticode configured" : "Unsigned executable and installer" };
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) prepareRelease();
