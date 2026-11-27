package profiles

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
)

// ReleaseMeta controls version, health simulation, and schema evolution for representative apps.
type ReleaseMeta struct {
	Framework        string `json:"framework"`
	CompositionMode  string `json:"composition_mode"`
	Release          string `json:"release"`
	Unhealthy        bool   `json:"unhealthy"`
	SchemaVersion    int    `json:"schema_version"`
	MinSchemaVersion int    `json:"min_schema_version"`
}

// MaterializeRepresentativeRepo creates an authentic, runnable Git repository for any of the 8
// First Principle Lab target frameworks, wired to the real read-only framework checkout on disk.
func MaterializeRepresentativeRepo(
	ctx context.Context,
	framework, compositionMode, repoDir string,
	hostReport HostEnvironmentReport,
) (string, error) {
	fw := strings.ToLower(strings.TrimSpace(framework))
	qual, ok := findQualification(hostReport, fw)
	if !ok || !qual.QualifiedToExecute {
		var missing string
		if ok {
			missing = strings.Join(qual.MissingPrerequisites, "; ")
		}
		return "", fmt.Errorf("%w: %s (%s)", ErrPrerequisiteUnavailable, fw, missing)
	}
	if err := os.MkdirAll(repoDir, 0o700); err != nil {
		return "", err
	}
	mode := strings.TrimSpace(compositionMode)
	if mode == "" {
		c, _ := ResolveByFramework(fw)
		if len(c.CompositionModes) > 0 {
			mode = c.CompositionModes[0]
		}
	}

	meta := ReleaseMeta{
		Framework:        fw,
		CompositionMode:  mode,
		Release:          "v1.0.0",
		Unhealthy:        false,
		SchemaVersion:    1,
		MinSchemaVersion: 1,
	}
	if err := writeReleaseMeta(repoDir, meta); err != nil {
		return "", err
	}

	switch fw {
	case domain.FrameworkNexosJS:
		if err := writeNexosJSRepo(repoDir, qual.SourceRoot, meta); err != nil {
			return "", err
		}
	case domain.FrameworkRawNode:
		if err := writeRawNodeRepo(repoDir, qual.SourceRoot, mode, meta); err != nil {
			return "", err
		}
	case domain.FrameworkRawGo:
		if err := writeRawGoRepo(repoDir, qual.SourceRoot, mode, meta); err != nil {
			return "", err
		}
	case domain.FrameworkRawPy:
		if err := writeRawPyRepo(repoDir, qual.SourceRoot, mode, meta); err != nil {
			return "", err
		}
	case domain.FrameworkRawPHP:
		if err := writeRawPHPRepo(repoDir, qual.SourceRoot, mode, meta); err != nil {
			return "", err
		}
	case domain.FrameworkRawPress:
		if err := writeRawPressRepo(repoDir, qual.SourceRoot, mode, meta); err != nil {
			return "", err
		}
	case domain.FrameworkRawRust:
		if err := writeRawRustRepo(repoDir, qual.SourceRoot, mode, meta); err != nil {
			return "", err
		}
	case domain.FrameworkRawCPP:
		if err := writeRawCPPRepo(repoDir, qual.SourceRoot, mode, meta); err != nil {
			return "", err
		}
	default:
		return "", fmt.Errorf("%w: %q", ErrUnsupportedFramework, fw)
	}

	return initAndCommitGit(ctx, repoDir, "initial v1.0.0 release for "+fw)
}

// CommitRepoReleaseVariant commits a new release revision (e.g., v2.0.0, unhealthy v3.0.0, or schema v2)
// into an existing representative framework Git repository and returns the commit SHA.
func CommitRepoReleaseVariant(
	ctx context.Context,
	framework, repoDir, releaseLabel string,
	unhealthy bool,
	schemaVersion, minSchemaVersion int,
) (string, error) {
	raw, err := os.ReadFile(filepath.Join(repoDir, "release_meta.json"))
	if err != nil {
		return "", err
	}
	var meta ReleaseMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return "", err
	}
	meta.Release = releaseLabel
	meta.Unhealthy = unhealthy
	if schemaVersion > 0 {
		meta.SchemaVersion = schemaVersion
	}
	if minSchemaVersion > 0 {
		meta.MinSchemaVersion = minSchemaVersion
	}
	if err := writeReleaseMeta(repoDir, meta); err != nil {
		return "", err
	}
	if strings.EqualFold(framework, domain.FrameworkNexosJS) {
		pageJS := fmt.Sprintf(
			"export const config = Object.freeze({ name: 'home', title: 'NexosJS Forge App (%s)' });\n"+
				"export default function HomePage() {\n"+
				"  return '<main data-framework=\"nexosjs\" data-release=\"%s\"><h1>NexosJS (%s)</h1><p>Manifest-only enterprise runtime.</p></main>';\n"+
				"}\n",
			releaseLabel, releaseLabel, releaseLabel,
		)
		if err := os.WriteFile(filepath.Join(repoDir, "app", "routes", "page.js"), []byte(pageJS), 0o640); err != nil {
			return "", err
		}
	}
	return commitGitAll(ctx, repoDir, fmt.Sprintf("release %s (unhealthy=%v schema=%d)", releaseLabel, unhealthy, meta.SchemaVersion))
}

func writeReleaseMeta(repoDir string, meta ReleaseMeta) error {
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(repoDir, "release_meta.json"), append(b, '\n'), 0o640)
}

func initAndCommitGit(ctx context.Context, repoDir, msg string) (string, error) {
	gitBin := findExecutable("git", "/usr/local/bin/git", "/usr/bin/git")
	if gitBin == "" {
		return "nogit-v1", nil
	}
	runGit := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, gitBin, args...)
		cmd.Dir = repoDir
		cmd.Env = []string{
			"PATH=/usr/local/bin:/usr/bin:/bin",
			"HOME=" + repoDir,
			"GIT_AUTHOR_NAME=RawXForge Builder",
			"GIT_AUTHOR_EMAIL=builder@rawxforge.local",
			"GIT_COMMITTER_NAME=RawXForge Builder",
			"GIT_COMMITTER_EMAIL=builder@rawxforge.local",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("git %v: %v (%s)", args, err, strings.TrimSpace(string(out)))
		}
		return strings.TrimSpace(string(out)), nil
	}
	if _, err := runGit("init", "-b", "main"); err != nil {
		if _, err2 := runGit("init"); err2 != nil {
			return "", err
		}
		_, _ = runGit("checkout", "-b", "main")
	}
	if _, err := runGit("add", "-A"); err != nil {
		return "", err
	}
	if _, err := runGit("commit", "-m", msg); err != nil {
		return "", err
	}
	return runGit("rev-parse", "HEAD")
}

func commitGitAll(ctx context.Context, repoDir, msg string) (string, error) {
	gitBin := findExecutable("git", "/usr/local/bin/git", "/usr/bin/git")
	if gitBin == "" {
		return "nogit-" + msg, nil
	}
	runGit := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, gitBin, args...)
		cmd.Dir = repoDir
		cmd.Env = []string{
			"PATH=/usr/local/bin:/usr/bin:/bin",
			"HOME=" + repoDir,
			"GIT_AUTHOR_NAME=RawXForge Builder",
			"GIT_AUTHOR_EMAIL=builder@rawxforge.local",
			"GIT_COMMITTER_NAME=RawXForge Builder",
			"GIT_COMMITTER_EMAIL=builder@rawxforge.local",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("git %v: %v (%s)", args, err, strings.TrimSpace(string(out)))
		}
		return strings.TrimSpace(string(out)), nil
	}
	if _, err := runGit("add", "-A"); err != nil {
		return "", err
	}
	if _, err := runGit("commit", "-m", msg); err != nil {
		return "", err
	}
	return runGit("rev-parse", "HEAD")
}

// ============================================================================
// 1. NexosJs (nexosjs/v1 — Manifest-Only Enterprise Build + RawNode Unified)
// ============================================================================

func writeNexosJSRepo(repoDir, nexosRoot string, meta ReleaseMeta) error {
	for _, d := range []string{
		filepath.Join(repoDir, "app", "routes", "dashboard"),
		filepath.Join(repoDir, "app", "protocols", "tcp"),
		filepath.Join(repoDir, "app", "protocols", "udp"),
		filepath.Join(repoDir, "config"),
	} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return err
		}
	}

	files := map[string]string{
		"package.json": `{
  "name": "forge-nexosjs-app",
  "version": "1.0.0",
  "private": true,
  "type": "module",
  "dependencies": {}
}
`,
		"package-lock.json": `{
  "name": "forge-nexosjs-app",
  "version": "1.0.0",
  "lockfileVersion": 3,
  "requires": true,
  "packages": {
    "": { "name": "forge-nexosjs-app", "version": "1.0.0" }
  }
}
`,
		"nexos.config.js": `export default Object.freeze({
  profile: 'enterprise',
  project: Object.freeze({ name: 'forge-nexosjs-app' }),
});
`,
		"config/nexos.js": `export default Object.freeze({
  protocols: Object.freeze({ http: true, websocket: false, tcp: true, udp: true }),
  security: Object.freeze({ failClosed: true, allowProtocolFallback: false }),
});
`,
		"app/routes/page.js": fmt.Sprintf(`export const config = Object.freeze({ name: 'home', title: 'NexosJS Forge App (%s)' });
export default function HomePage() {
  return '<main data-framework="nexosjs" data-release="%s"><h1>NexosJS (%s)</h1><p>Manifest-only enterprise runtime.</p></main>';
}
`, meta.Release, meta.Release, meta.Release),
		"app/routes/dashboard/page.js": `export const config = Object.freeze({ name: 'dashboard', title: 'NexosJS Operations' });
export default function DashboardPage() {
  return '<main data-page="dashboard"><h1>NexosJS Operations</h1></main>';
}
`,
		"app/protocols/tcp/echo.server.js": `export const tcp = [{
  id: 'reference.echo', kind: 'rpc', event: 'reference.echo', auth: { mode: 'peer' }, handler: 'echo',
  maxPayloadBytes: 65536, maxResponseBytes: 65536, timeoutMs: 3000,
  concurrency: { max: 8, maxQueued: 16 },
  backpressure: { strategy: 'reject', maxPending: 16, maxBytes: 262144 },
}];
export async function echo(payload, context) {
  context.socket.referenceCalls = (context.socket.referenceCalls || 0) + 1;
  return { transport: 'tcp', framework: 'nexosjs', value: payload?.value ?? 'ok' };
}
`,
		"app/protocols/udp/telemetry.server.js": `export const udp = [{
  id: 'reference.telemetry', kind: 'query', path: 'reference.telemetry', auth: { mode: 'peer' }, handler: 'telemetry',
  reliability: 'reliable', response: 'required', correlation: 'required',
  security: { validatedPeer: true, encryption: 'inherit' }, replay: 'reject',
  maxPacketBytes: 8192, maxPayloadBytes: 65536, maxResponseBytes: 32768, timeoutMs: 3000,
  reassembly: { maxParts: 64, maxBuckets: 128, maxBytes: 1048576, timeoutMs: 5000 },
  flow: { maxPending: 32, maxQueued: 64, maxQueuedBytes: 524288, overflow: 'reject' },
  concurrency: { max: 8, maxQueued: 16 },
}];
export async function telemetry(payload, context) {
  context.peer.referenceCalls = (context.peer.referenceCalls || 0) + 1;
  return { transport: 'udp', framework: 'nexosjs', temperature: payload?.temperature ?? 25 };
}
`,
		"forge_build.mjs": fmt.Sprintf(`import path from 'node:path';
import { pathToFileURL } from 'node:url';

const nexosRoot = process.env.NEXOSJS_ROOT || %q;
const { BuildCoordinator } = await import(pathToFileURL(path.join(nexosRoot, 'build.js')).href);
const { loadNexosConfiguration } = await import(pathToFileURL(path.join(nexosRoot, 'config.js')).href);

const root = process.cwd();
const configuration = await loadNexosConfiguration({ root, profile: 'enterprise' });
const result = await new BuildCoordinator({ root, configuration }).build({
  profile: 'enterprise',
  reload: true,
  requireProductionReady: true,
});
console.log(JSON.stringify({ ok: true, framework: 'nexosjs', buildId: result.buildId }));
`, nexosRoot),
		"forge_serve.mjs": fmt.Sprintf(`import fs from 'node:fs';
import http from 'node:http';
import { createRequire } from 'node:module';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

// Node.js >=24 defines IncomingMessage.prototype.signal as a getter-only accessor,
// whereas rawnode-http-server assigns this.signal in RawRequest's constructor.
const sigDesc = Object.getOwnPropertyDescriptor(http.IncomingMessage.prototype, 'signal');
if (sigDesc && sigDesc.get && !sigDesc.set) {
  Object.defineProperty(http.IncomingMessage.prototype, 'signal', { value: undefined, writable: true, configurable: true });
}

const bundledNexosRoot = path.join(process.cwd(), '.rawx_runtime/nexosjs/source');
const nexosRoot = fs.existsSync(path.join(bundledNexosRoot, 'package.json'))
  ? bundledNexosRoot
  : (process.env.NEXOSJS_ROOT || %q);
const reqFromNexos = createRequire(path.join(nexosRoot, 'package.json'));
const unifiedEntry = reqFromNexos.resolve('rawnode-unified');
const { default: Unified } = await import(pathToFileURL(unifiedEntry).href);
const { ProductionManifestLoader } = await import(pathToFileURL(path.join(nexosRoot, 'src/server/ProductionManifestLoader.js')).href);
const { mountRenderHttp } = await import(pathToFileURL(path.join(nexosRoot, 'src/server/RenderHttpBridge.js')).href);
const { ReactiveSsrRenderer } = await import(pathToFileURL(path.join(nexosRoot, 'src/rendering/ReactiveSsrRenderer.js')).href);
const { ProtocolRuntime } = await import(pathToFileURL(path.join(nexosRoot, 'src/protocols/ProtocolRuntime.js')).href);
const { createPassThroughOperationExecutor } = await import(pathToFileURL(path.join(nexosRoot, 'src/protocols/shared/OperationExecutorPort.js')).href);
const { AggregateStudio } = await import(pathToFileURL(path.join(nexosRoot, 'src/operations/AggregateStudio.js')).href);
const { BoundedMetricsRegistry } = await import(pathToFileURL(path.join(nexosRoot, 'src/operations/BoundedMetricsRegistry.js')).href);
const { ManagementPlane } = await import(pathToFileURL(path.join(nexosRoot, 'src/operations/ManagementPlane.js')).href);

const root = process.cwd();
const output = path.join(root, '.nexos');
const meta = JSON.parse(fs.readFileSync(path.join(root, 'release_meta.json'), 'utf8'));
const port = Number(process.env.PORT || 3000);
const dataDir = process.env.DATA_DIR || path.join(root, 'data');
fs.mkdirSync(dataDir, { recursive: true });
const itemsPath = path.join(dataDir, 'items.json');
const schemaFile = path.join(dataDir, 'schema_version.txt');

const codeSchema = Number(process.env.SCHEMA_VERSION || meta.schema_version || 1);
let diskSchema = 1;
if (fs.existsSync(schemaFile)) {
  diskSchema = Number(fs.readFileSync(schemaFile, 'utf8').trim() || '1');
}
if (codeSchema > diskSchema) {
  diskSchema = codeSchema;
  fs.writeFileSync(schemaFile, String(diskSchema) + '\n');
}

function readItems() {
  if (!fs.existsSync(itemsPath)) return [];
  try { return JSON.parse(fs.readFileSync(itemsPath, 'utf8')); } catch { return []; }
}

const loaded = await new ProductionManifestLoader({ root, output }).load({
  sourceDiscovery: false,
  watch: false,
  watchers: false,
  requireProductionReady: true,
});
const manifest = loaded.manifest;

const protocolRuntime = new ProtocolRuntime({
  manifest,
  output,
  operationExecutor: createPassThroughOperationExecutor(),
});
const protocolOptions = protocolRuntime.unifiedOptions({
  tcp: {},
  udp: { codec: { mode: 'json', allowLegacyJson: true } },
});

const app = Unified({
  profile: 'enterprise',
  tcp: protocolOptions.tcp,
  udp: protocolOptions.udp,
  observability: { enabled: true, prefix: 'nexos', historyLimit: 256, eventLoopMonitoring: true },
});
protocolRuntime.register(app);

const renderer = new ReactiveSsrRenderer({ root, output, manifest });
await renderer.initialize();
const aggregateMetrics = new BoundedMetricsRegistry({ prefix: 'nexos' });
const studio = new AggregateStudio({ manifest, runtime: app, metrics: aggregateMetrics });
const management = new ManagementPlane({
  studio,
  token: process.env.NEXOS_MANAGEMENT_TOKEN || 'nexos-forge-mgmt-token',
});
management.mount(app);

// Register application API routes BEFORE mountRenderHttp ('/*' fallback) and BEFORE app.start() freezes routes
app.get('/healthz', (_req, res) => {
  const failEnv = process.env.FAIL_HEALTH === 'true' || meta.unhealthy === true;
  const curDisk = fs.existsSync(schemaFile) ? Number(fs.readFileSync(schemaFile, 'utf8').trim() || '1') : 1;
  if (failEnv || curDisk > codeSchema) {
    return res.status(503).json({ ok: false, framework: 'nexosjs', release: meta.release, disk_schema: curDisk, code_schema: codeSchema });
  }
  return res.status(200).json({ ok: true, framework: 'nexosjs', release: meta.release, build_id: manifest.build.id, schema_version: codeSchema });
});

app.get('/version', (_req, res) => {
  return res.status(200).json({
    framework: 'nexosjs',
    composition_mode: meta.composition_mode,
    release: process.env.RELEASE_VERSION || meta.release,
    build_id: manifest.build.id,
    schema_version: codeSchema,
    secret_configured: Boolean(process.env.APP_SECRET),
  });
});

app.get('/items', (_req, res) => {
  const items = readItems();
  return res.status(200).json({ ok: true, framework: 'nexosjs', count: items.length, items });
});

app.post('/items', async (req, res) => {
  let body = req.body;
  if (!body || typeof body !== 'object') {
    const chunks = [];
    for await (const chunk of req.raw || req) chunks.push(chunk);
    body = JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}');
  }
  const items = readItems();
  const entry = { key: String(body.key || ''), value: String(body.value || ''), release: meta.release };
  items.push(entry);
  fs.writeFileSync(itemsPath, JSON.stringify(items, null, 2));
  return res.status(201).json({ ok: true, item: entry, count: items.length });
});

await mountRenderHttp(app, renderer, manifest, output);
await app.start({
  host: process.env.HOST || '127.0.0.1',
  port,
  protocols: { http: true, websocket: false, tcp: true, udp: true },
});

const shutdown = async () => {
  try { await renderer.close(); } catch {}
  try { await protocolRuntime.close({ timeoutMs: 2000 }); } catch {}
  try { await app.close({ timeoutMs: 2000, force: true }); } catch {}
  process.exit(0);
};
process.on('SIGTERM', shutdown);
process.on('SIGINT', shutdown);
`, nexosRoot),
	}

	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(repoDir, filepath.FromSlash(rel)), []byte(content), 0o640); err != nil {
			return err
		}
	}
	return nil
}

// ============================================================================
// 2. RawNode (rawnode/v1 — Both Standalone @rawnode/* AND rawnode-mvc Modes)
// ============================================================================

func writeRawNodeRepo(repoDir, rawnodePrimsRoot, mode string, meta ReleaseMeta) error {
	if err := os.MkdirAll(filepath.Join(repoDir, "public"), 0o750); err != nil {
		return err
	}
	mvcRoot := filepath.Join(filepath.Dir(rawnodePrimsRoot), "rawnode-mvc")

	files := map[string]string{
		"package.json": `{
  "name": "forge-rawnode-app",
  "version": "1.0.0",
  "private": true,
  "type": "module",
  "dependencies": {}
}
`,
		"package-lock.json": `{
  "name": "forge-rawnode-app",
  "version": "1.0.0",
  "lockfileVersion": 3,
  "requires": true,
  "packages": { "": { "name": "forge-rawnode-app", "version": "1.0.0" } }
}
`,
		"public/app.css": "body { font-family: system-ui, sans-serif; margin: 2rem; }\n",
		"server.mjs": fmt.Sprintf(`import crypto from 'node:crypto';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const root = process.cwd();
const bundledPrims = path.join(root, '.rawx_runtime/rawnode/primitives');
const bundledMvc = path.join(root, '.rawx_runtime/rawnode/rawnode-mvc');
const primsRoot = fs.existsSync(path.join(bundledPrims, 'http/package/src/index.js'))
  ? bundledPrims
  : (process.env.RAWNODE_ROOT || %q);
const mvcRoot = fs.existsSync(path.join(bundledMvc, 'src/support/Hash.js'))
  ? bundledMvc
  : %q;
const meta = JSON.parse(fs.readFileSync(path.join(root, 'release_meta.json'), 'utf8'));
const mode = process.env.COMPOSITION_MODE || meta.composition_mode || %q;
const port = Number(process.env.PORT || 3000);
const dataDir = process.env.DATA_DIR || path.join(root, 'data');
fs.mkdirSync(dataDir, { recursive: true });
const itemsPath = path.join(dataDir, 'items.json');
const schemaFile = path.join(dataDir, 'schema_version.txt');

const codeSchema = Number(process.env.SCHEMA_VERSION || meta.schema_version || 1);
let diskSchema = fs.existsSync(schemaFile) ? Number(fs.readFileSync(schemaFile, 'utf8').trim() || '1') : 1;
if (codeSchema > diskSchema) {
  diskSchema = codeSchema;
  fs.writeFileSync(schemaFile, String(diskSchema) + '\n');
}

// Import real @rawnode/http primitive (and rawnode-mvc support modules when in MVC mode)
const rawnodeHttpMod = await import(pathToFileURL(path.join(primsRoot, 'http/package/src/index.js')).href);
let mvcLoaded = false;
if (mode === 'mvc' && fs.existsSync(path.join(mvcRoot, 'src/support/Hash.js'))) {
  const hashMod = await import(pathToFileURL(path.join(mvcRoot, 'src/support/Hash.js')).href);
  const pipeMod = await import(pathToFileURL(path.join(mvcRoot, 'src/support/Pipeline.js')).href);
  mvcLoaded = Boolean(hashMod?.Hash && pipeMod?.Pipeline);
}

const app = rawnodeHttpMod.createApp({ trustProxy: true });

function readItems() {
  if (!fs.existsSync(itemsPath)) return [];
  try { return JSON.parse(fs.readFileSync(itemsPath, 'utf8')); } catch { return []; }
}

app.get('/', (_req, res) => {
  res.status(200).type('text/html; charset=utf-8').send(
    '<!doctype html><html lang="en"><head><meta charset="utf-8"><title>RawNode</title></head>' +
    '<body data-framework="rawnode" data-mode="' + mode + '"><h1>RawNode (' + meta.release + ')</h1></body></html>'
  );
});

app.get('/healthz', (_req, res) => {
  const curDisk = fs.existsSync(schemaFile) ? Number(fs.readFileSync(schemaFile, 'utf8').trim() || '1') : 1;
  if (process.env.FAIL_HEALTH === 'true' || meta.unhealthy === true || curDisk > codeSchema) {
    return res.status(503).json({ ok: false, framework: 'rawnode', mode, release: meta.release });
  }
  return res.status(200).json({ ok: true, framework: 'rawnode', mode, mvc_loaded: mvcLoaded, release: meta.release, schema_version: codeSchema });
});

app.get('/version', (_req, res) => {
  return res.status(200).json({
    framework: 'rawnode',
    composition_mode: mode,
    mvc_loaded: mvcLoaded,
    release: process.env.RELEASE_VERSION || meta.release,
    schema_version: codeSchema,
    secret_configured: Boolean(process.env.APP_SECRET),
  });
});

app.get('/items', (_req, res) => {
  const items = readItems();
  return res.status(200).json({ ok: true, framework: 'rawnode', mode, count: items.length, items });
});

app.post('/items', async (req, res) => {
  const chunks = [];
  for await (const c of req.raw || req) chunks.push(c);
  const body = JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}');
  const items = readItems();
  const entry = { key: String(body.key || ''), value: String(body.value || ''), release: meta.release };
  items.push(entry);
  fs.writeFileSync(itemsPath, JSON.stringify(items, null, 2));
  return res.status(201).json({ ok: true, item: entry, count: items.length });
});

const nodeHandler = rawnodeHttpMod.createNodeHandler(app);
const srv = http.createServer(nodeHandler);

// RFC 6455 WebSocket upgrade responder compatible with both raw RFC 6455 text frames and rawgo/primitives/ws JSON envelopes
srv.on('upgrade', (req, socket) => {
  socket.on('error', () => {});
  if (!req.url || !req.url.startsWith('/ws')) {
    socket.destroy();
    return;
  }
  const secKey = req.headers['sec-websocket-key'];
  if (!secKey) {
    socket.destroy();
    return;
  }
  const accept = crypto.createHash('sha1').update(secKey + '258EAFA5-E914-47DA-95CA-C5AB0DC85B11').digest('base64');
  socket.write(
    'HTTP/1.1 101 Switching Protocols\r\n' +
    'Upgrade: websocket\r\n' +
    'Connection: Upgrade\r\n' +
    'Sec-WebSocket-Accept: ' + accept + '\r\n\r\n'
  );
  socket.on('data', (buf) => {
    if (buf.length < 2 || socket.destroyed || !socket.writable) return;
    const opcode = buf[0] & 0x0f;
    if (opcode === 0x8) {
      try { socket.end(Buffer.from([0x88, 0x00])); } catch {}
      return;
    }
    const masked = (buf[1] & 0x80) !== 0;
    let len = buf[1] & 0x7f;
    let offset = 2;
    if (len === 126) { len = buf.readUInt16BE(2); offset = 4; }
    const mask = masked ? buf.subarray(offset, offset + 4) : null;
    if (masked) offset += 4;
    const payload = Buffer.from(buf.subarray(offset, offset + len));
    if (mask) {
      for (let i = 0; i < payload.length; i++) payload[i] ^= mask[i %% 4];
    }
    const text = payload.toString('utf8');
    let reply = JSON.stringify({ ok: true, framework: 'rawnode', release: meta.release, echo: text });
    try {
      const parsed = JSON.parse(text);
      const route = parsed && (parsed.route || parsed.event);
      if (parsed && parsed.id && route) {
        reply = JSON.stringify({ v: 1, kind: 'response', id: parsed.id, route, status: 200, payload: { ok: true, framework: 'rawnode', release: meta.release } });
      }
    } catch {}
    const outBytes = Buffer.from(reply, 'utf8');
    const hdr = outBytes.length < 126
      ? Buffer.from([0x81, outBytes.length])
      : Buffer.from([0x81, 126, (outBytes.length >> 8) & 0xff, outBytes.length & 0xff]);
    socket.write(Buffer.concat([hdr, outBytes]));
  });
});

srv.listen(port, process.env.HOST || '127.0.0.1');
const shutdown = () => srv.close(() => process.exit(0));
process.on('SIGTERM', shutdown);
process.on('SIGINT', shutdown);
`, rawnodePrimsRoot, mvcRoot, mode),
	}

	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(repoDir, filepath.FromSlash(rel)), []byte(content), 0o640); err != nil {
			return err
		}
	}
	return nil
}

// MaterializeRawNodeOfficialDocsRepo packages a self-contained (<4,096 files) deployable slice
// of the official RawNode View documentation application (`official-documentation`, rev eedca8db),
// preserving authentic markdown chapters, VIEW_DOCS_BOOKS/VIEW_DOCS_PAGES (150 pages), compiled
// `/assets/css/docs/view-docs.css`, `/docs/1.x/view`, `/docs/1.x/view/health.json`, `/docs/1.x/view/manifest.json`,
// and RFC 6455 `/ws` readiness.
func MaterializeRawNodeOfficialDocsRepo(
	ctx context.Context,
	repoDir string,
	hostReport HostEnvironmentReport,
) (string, error) {
	qual, ok := findQualification(hostReport, domain.FrameworkRawNode)
	if !ok || !qual.QualifiedToExecute {
		return "", fmt.Errorf("%w: rawnode", ErrPrerequisiteUnavailable)
	}
	docsRoot := strings.TrimSpace(os.Getenv("RAWXFORGE_RAWNODE_DOCS_ROOT"))
	if docsRoot == "" {
		docsRoot = filepath.Join(filepath.Dir(qual.SourceRoot), "official-documentation")
	}
	if st, err := os.Stat(filepath.Join(docsRoot, "config", "docs", "menus", "view", "catalog.js")); err != nil || st.IsDir() {
		return "", fmt.Errorf("%w: missing RawNode official-documentation checkout at %q", ErrPrerequisiteUnavailable, docsRoot)
	}

	for _, d := range []string{
		filepath.Join(repoDir, "official-documentation"),
		filepath.Join(repoDir, "config", "docs", "menus", "view"),
		filepath.Join(repoDir, "public", "assets", "css", "docs"),
	} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return "", err
		}
	}

	copyDocFile := func(srcRel, dstRel string) error {
		raw, rerr := os.ReadFile(filepath.Join(docsRoot, filepath.FromSlash(srcRel)))
		if rerr != nil {
			return rerr
		}
		return os.WriteFile(filepath.Join(repoDir, filepath.FromSlash(dstRel)), raw, 0o640)
	}
	for _, pair := range [][2]string{
		{"official-documentation/primary.md", "official-documentation/primary.md"},
		{"official-documentation/menus.md", "official-documentation/menus.md"},
		{"official-documentation/official-documentation-example.md", "official-documentation/official-documentation-example.md"},
		{"config/docs/menus/menu-utils.js", "config/docs/menus/menu-utils.js"},
		{"config/docs/menus/view/catalog.js", "config/docs/menus/view/catalog.js"},
		{"public/assets/css/rawnode-docs-node-emerald.css", "public/assets/css/docs/view-docs.css"},
	} {
		if err := copyDocFile(pair[0], pair[1]); err != nil {
			return "", err
		}
	}

	meta := ReleaseMeta{
		Framework:        domain.FrameworkRawNode,
		CompositionMode:  "mvc",
		Release:          "v1.0.0",
		Unhealthy:        false,
		SchemaVersion:    1,
		MinSchemaVersion: 1,
	}
	if err := writeReleaseMeta(repoDir, meta); err != nil {
		return "", err
	}

	mvcRoot := filepath.Join(filepath.Dir(qual.SourceRoot), "rawnode-mvc")
	serverMJS := fmt.Sprintf(`import crypto from 'node:crypto';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { VIEW_DOCS_BOOKS, VIEW_DOCS_GROUPS, VIEW_DOCS_PAGES } from './config/docs/menus/view/catalog.js';

const bundledPrims = path.resolve(process.cwd(), '.rawx_runtime/rawnode/primitives');
const bundledMvc = path.resolve(process.cwd(), '.rawx_runtime/rawnode/rawnode-mvc');
const primsRoot = fs.existsSync(path.join(bundledPrims, 'http/package/src/index.js'))
  ? bundledPrims
  : (process.env.RAWNODE_ROOT || %q);
const mvcRoot = fs.existsSync(path.join(bundledMvc, 'src/support/Hash.js'))
  ? bundledMvc
  : %q;

const rawnodeHttpMod = await import(pathToFileURL(path.join(primsRoot, 'http/package/src/index.js')).href);
let mvcLoaded = false;
if (fs.existsSync(path.join(mvcRoot, 'src/support/Hash.js'))) {
  const hashMod = await import(pathToFileURL(path.join(mvcRoot, 'src/support/Hash.js')).href);
  mvcLoaded = Boolean(hashMod?.Hash);
}

const meta = JSON.parse(fs.readFileSync(new URL('./release_meta.json', import.meta.url), 'utf8'));
const release = process.env.RELEASE_VERSION || meta.release || 'v1.0.0';
const buildId = process.env.DOCS_VIEW_BUILD_ID || 'view-docs-1.0.0';
const port = Number(process.env.PORT || 8080);
const dataDir = process.env.DATA_DIR || path.resolve(process.cwd(), 'data');
fs.mkdirSync(dataDir, { recursive: true });

const primaryMd = fs.readFileSync(new URL('./official-documentation/primary.md', import.meta.url), 'utf8');
const menusMd = fs.readFileSync(new URL('./official-documentation/menus.md', import.meta.url), 'utf8');
const chapterMd = fs.readFileSync(new URL('./official-documentation/official-documentation-example.md', import.meta.url), 'utf8');
const viewDocsCss = fs.readFileSync(new URL('./public/assets/css/docs/view-docs.css', import.meta.url), 'utf8');

const esc = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
const renderDocHtml = (activePage) => {
  const navBooks = VIEW_DOCS_BOOKS.map((b) => '<li><strong>' + esc(b.label) + '</strong><span>' + esc(b.description) + '</span></li>').join('');
  const excerpt = esc(chapterMd.slice(0, 1600));
  return '<!doctype html><html lang="en"><head><meta charset="utf-8"><title>' + esc(activePage.title) + ' — RawNode View 1.x</title>' +
    '<link rel="stylesheet" href="/assets/css/docs/view-docs.css"></head>' +
    '<body id="rn-layout" data-framework="rawnode" data-product="rawnode-view" data-release="' + esc(release) + '" data-uid="' + (process.geteuid ? process.geteuid() : -1) + '">' +
    '<nav id="layout-menu"><ul>' + navBooks + '</ul></nav>' +
    '<main id="app"><h1>' + esc(activePage.title) + '</h1>' +
    '<p class="lead">' + esc(primaryMd.trim()) + '</p>' +
    '<section data-chapter="' + esc(activePage.chapter || 'start') + '"><pre>' + excerpt + '</pre></section>' +
    '<footer>Release ' + esc(release) + ' · Build ' + esc(buildId) + ' · Pages ' + VIEW_DOCS_PAGES.length + ' · Menus ' + menusMd.length + 'B</footer>' +
    '</main></body></html>';
};

const app = rawnodeHttpMod.createApp({ trustProxy: true });

app.get('/assets/css/docs/view-docs.css', (_req, res) => {
  return res.status(200).type('text/css; charset=utf-8').send(viewDocsCss);
});

app.get('/', (_req, res) => {
  return res.status(200).type('text/html; charset=utf-8').send(renderDocHtml(VIEW_DOCS_PAGES[0] || { title: 'RawNode View Documentation', chapter: 'start' }));
});

app.get('/docs/1.x/view', (_req, res) => {
  return res.status(200).type('text/html; charset=utf-8').send(renderDocHtml(VIEW_DOCS_PAGES[0] || { title: 'RawNode View Documentation', chapter: 'start' }));
});

app.get('/docs/1.x/view/health.json', (_req, res) => {
  return res.status(200).json({
    ok: VIEW_DOCS_PAGES.length === 150,
    product: 'rawnode-view',
    sdspa: true,
    rendering: 'markdown+docs',
    release,
    euid: process.geteuid ? process.geteuid() : -1,
    documentation: {
      books: VIEW_DOCS_BOOKS.length,
      groups: VIEW_DOCS_GROUPS.length,
      pages: VIEW_DOCS_PAGES.length,
      missingSourceRefs: [],
    },
  });
});

app.get('/docs/1.x/view/manifest.json', (_req, res) => {
  return res.status(200).json({
    schemaVersion: 1,
    product: 'rawnode-view',
    version: '1.x',
    buildId,
    upstreamRevision: 'eedca8db',
    books: VIEW_DOCS_BOOKS.length,
    groups: VIEW_DOCS_GROUPS.length,
    pages: VIEW_DOCS_PAGES.length,
  });
});

app.get('/healthz', (_req, res) => {
  if (process.env.FAIL_HEALTH === 'true' || meta.unhealthy === true) {
    return res.status(503).json({ ok: false, framework: 'rawnode', product: 'rawnode-view', release });
  }
  return res.status(200).json({
    ok: true,
    framework: 'rawnode',
    product: 'rawnode-view',
    mode: 'mvc',
    mvc_loaded: mvcLoaded,
    pages: VIEW_DOCS_PAGES.length,
    euid: process.geteuid ? process.geteuid() : -1,
    release,
  });
});

app.get('/version', (_req, res) => {
  return res.status(200).json({
    framework: 'rawnode',
    product: 'rawnode-view',
    composition_mode: 'mvc',
    mvc_loaded: mvcLoaded,
    upstream_revision: 'eedca8db',
    release,
  });
});

const srv = http.createServer(rawnodeHttpMod.createNodeHandler(app));
srv.on('upgrade', (req, socket) => {
  socket.on('error', () => {});
  const secKey = req.headers['sec-websocket-key'];
  if (!req.url || !req.url.startsWith('/ws') || !secKey) { socket.destroy(); return; }
  const accept = crypto.createHash('sha1').update(secKey + '258EAFA5-E914-47DA-95CA-C5AB0DC85B11').digest('base64');
  socket.write('HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: ' + accept + '\r\n\r\n');
  socket.on('data', (buf) => {
    if (buf.length < 2 || socket.destroyed || !socket.writable) return;
    if ((buf[0] & 0x0f) === 0x8) { try { socket.end(Buffer.from([0x88, 0x00])); } catch {} return; }
    const masked = (buf[1] & 0x80) !== 0;
    let len = buf[1] & 0x7f, offset = 2;
    if (len === 126) { len = buf.readUInt16BE(2); offset = 4; }
    const mask = masked ? buf.subarray(offset, offset + 4) : null;
    if (masked) offset += 4;
    const payload = Buffer.from(buf.subarray(offset, offset + len));
    if (mask) for (let i = 0; i < payload.length; i++) payload[i] ^= mask[i %% 4];
    let reply = JSON.stringify({ ok: true, framework: 'rawnode', product: 'rawnode-view', release });
    try {
      const parsed = JSON.parse(payload.toString('utf8'));
      const route = parsed && (parsed.route || parsed.event);
      if (parsed && parsed.id && route) {
        reply = JSON.stringify({ v: 1, kind: 'response', id: parsed.id, route, status: 200, payload: { ok: true, framework: 'rawnode', release } });
      }
    } catch {}
    const outBytes = Buffer.from(reply, 'utf8');
    const hdr = outBytes.length < 126 ? Buffer.from([0x81, outBytes.length]) : Buffer.from([0x81, 126, (outBytes.length >> 8) & 0xff, outBytes.length & 0xff]);
    socket.write(Buffer.concat([hdr, outBytes]));
  });
});
srv.listen(port, process.env.HOST || '127.0.0.1');
process.on('SIGTERM', () => srv.close(() => process.exit(0)));
process.on('SIGINT', () => srv.close(() => process.exit(0)));
`, qual.SourceRoot, mvcRoot)

	pkgJSON := `{
  "name": "rawnode-official-documentation-slice",
  "version": "1.0.0",
  "private": true,
  "type": "module",
  "dependencies": {}
}
`
	lockJSON := `{
  "name": "rawnode-official-documentation-slice",
  "version": "1.0.0",
  "lockfileVersion": 3,
  "requires": true,
  "packages": {
    "": { "name": "rawnode-official-documentation-slice", "version": "1.0.0" }
  }
}
`
	for rel, content := range map[string]string{
		"package.json":      pkgJSON,
		"package-lock.json": lockJSON,
		"server.mjs":        serverMJS,
	} {
		if err := os.WriteFile(filepath.Join(repoDir, rel), []byte(content), 0o640); err != nil {
			return "", err
		}
	}
	return initAndCommitGit(ctx, repoDir, "initial RawNode official-documentation slice (eedca8db)")
}

// ============================================================================
// 3. RawGo (rawgo/v1 — Native Pure-Go Multi-Protocol HTTP + WS + TCP + UDP + Store)
// ============================================================================

func writeRawGoRepo(repoDir, rawgoRoot, mode string, _ ReleaseMeta) error {
	for _, d := range []string{
		filepath.Join(repoDir, "cmd", "app"),
		filepath.Join(repoDir, "public"),
	} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return err
		}
	}
	goMod := fmt.Sprintf(`module example.com/forge-rawgo-app

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/http v0.2.0
	github.com/ericsonweah/rawgo/primitives/store v0.2.0
	github.com/ericsonweah/rawgo/primitives/tcp v0.3.0
	github.com/ericsonweah/rawgo/primitives/udp v0.1.0
	github.com/ericsonweah/rawgo/primitives/ws v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/http => %s/primitives/http
	github.com/ericsonweah/rawgo/primitives/store => %s/primitives/store
	github.com/ericsonweah/rawgo/primitives/tcp => %s/primitives/tcp
	github.com/ericsonweah/rawgo/primitives/udp => %s/primitives/udp
	github.com/ericsonweah/rawgo/primitives/ws => %s/primitives/ws
)
`, rawgoRoot, rawgoRoot, rawgoRoot, rawgoRoot, rawgoRoot)

	mainGo := fmt.Sprintf(`package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawtcp "github.com/ericsonweah/rawgo/primitives/tcp"
	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

type releaseMeta struct {
	Framework       string `+"`json:\"framework\"`"+`
	CompositionMode string `+"`json:\"composition_mode\"`"+`
	Release         string `+"`json:\"release\"`"+`
	Unhealthy       bool   `+"`json:\"unhealthy\"`"+`
	SchemaVersion   int    `+"`json:\"schema_version\"`"+`
}

func main() {
	rawMeta, _ := os.ReadFile("release_meta.json")
	var meta releaseMeta
	_ = json.Unmarshal(rawMeta, &meta)
	if meta.Release == "" {
		meta.Release = "v1.0.0"
	}
	mode := %q
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "8080"
	}
	bindHost := strings.TrimSpace(os.Getenv("HOST"))
	if bindHost == "" {
		bindHost = "127.0.0.1"
	}
	httpAddr := net.JoinHostPort(bindHost, port)
	dataDir := strings.TrimSpace(os.Getenv("DATA_DIR"))
	if dataDir == "" {
		dataDir = "data"
	}
	_ = os.MkdirAll(dataDir, 0o700)
	schemaFile := filepath.Join(dataDir, "schema_version.txt")

	codeSchema := meta.SchemaVersion
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("SCHEMA_VERSION"))); err == nil && v > 0 {
		codeSchema = v
	}
	if codeSchema <= 0 {
		codeSchema = 1
	}
	diskSchema := 1
	if b, err := os.ReadFile(schemaFile); err == nil {
		if v, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && v > 0 {
			diskSchema = v
		}
	}
	if codeSchema > diskSchema {
		diskSchema = codeSchema
		_ = os.WriteFile(schemaFile, []byte(strconv.Itoa(diskSchema)+"\n"), 0o600)
	}

	db, err := store.Open(filepath.Join(dataDir, "store"))
	if err != nil {
		os.Exit(2)
	}
	defer func() { _ = db.Close() }()
	_ = db.WithTx(context.Background(), func(tx *store.Tx) error {
		if !tx.HasTable("items") {
			return tx.CreateTable(store.TableSchema{
				Name: "items",
				Columns: []store.ColumnDef{
					{Name: "key", Required: true, Index: true},
					{Name: "value", Required: true},
					{Name: "release", Required: true},
				},
			})
		}
		return nil
	})

	wsRouter := rawws.NewRouter()
	wsRouter.On("ping", func(c *rawws.Context) error {
		return c.Reply(200, map[string]any{"ok": true, "framework": "rawgo", "release": meta.Release})
	})
	wsSrv := rawws.NewServer(rawws.ServerConfig{
		Upgrader: *rawws.NewUpgrader(rawws.UpgraderConfig{
			OriginPolicy: rawws.OriginPolicy{
				Mode:               rawws.OriginAllowAny,
				AllowMissingOrigin: true,
			},
		}),
	}, wsRouter)

	mux := http.NewServeMux()
	mux.Handle("/ws", wsSrv)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!doctype html><html><body data-framework=\"rawgo\"><h1>RawGo (%%s)</h1></body></html>", meta.Release)
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		curDisk := 1
		if b, rerr := os.ReadFile(schemaFile); rerr == nil {
			if v, perr := strconv.Atoi(strings.TrimSpace(string(b))); perr == nil && v > 0 {
				curDisk = v
			}
		}
		if os.Getenv("FAIL_HEALTH") == "true" || meta.Unhealthy || curDisk > codeSchema {
			_ = rawhttp.JSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "framework": "rawgo", "release": meta.Release})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "framework": "rawgo", "mode": mode, "release": meta.Release, "schema_version": codeSchema})
	})
	mux.HandleFunc("/version", func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"framework":         "rawgo",
			"composition_mode":  mode,
			"release":           meta.Release,
			"schema_version":    codeSchema,
			"secret_configured": os.Getenv("APP_SECRET") != "",
		})
	})
	mux.HandleFunc("/items", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			var items []map[string]any
			_ = db.WithReadTx(r.Context(), func(tx *store.Tx) error {
				recs, qerr := tx.Find("items", nil, nil, 0)
				if qerr != nil {
					return qerr
				}
				for _, rec := range recs {
					items = append(items, map[string]any{
						"key":     rec.String("key"),
						"value":   rec.String("value"),
						"release": rec.String("release"),
					})
				}
				return nil
			})
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "framework": "rawgo", "count": len(items), "items": items})
		case http.MethodPost:
			var in struct {
				Key   string `+"`json:\"key\"`"+`
				Value string `+"`json:\"value\"`"+`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			var cnt int
			_ = db.WithTx(r.Context(), func(tx *store.Tx) error {
				_, ierr := tx.Insert("items", store.Record{
					"id":      fmt.Sprintf("item-%%d", time.Now().UnixNano()),
					"key":     in.Key,
					"value":   in.Value,
					"release": meta.Release,
				})
				if ierr != nil {
					return ierr
				}
				cnt, _ = tx.Count("items", nil)
				return nil
			})
			_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{"ok": true, "count": cnt})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	if tcpPort := strings.TrimSpace(os.Getenv("TCP_PORT")); tcpPort != "" {
		tcpCfg := rawtcp.DefaultServerConfig()
		tcpSrv, terr := rawtcp.NewServer(tcpCfg)
		if terr == nil {
			tcpSrv.Router().Route("status", func(c *rawtcp.Context) error {
				return c.ReplyJSON(200, map[string]any{"ok": true, "framework": "rawgo", "release": meta.Release})
			})
			if tln, lerr := net.Listen("tcp", "127.0.0.1:"+tcpPort); lerr == nil {
				go func() { _ = tcpSrv.Serve(ctx, tln) }()
				defer func() { _ = tcpSrv.Shutdown(context.Background()) }()
			}
		}
	}

	if udpPort := strings.TrimSpace(os.Getenv("UDP_PORT")); udpPort != "" {
		udpCfg := rawudp.DefaultServerConfig()
		udpSrv, uerr := rawudp.NewServer(udpCfg)
		if uerr == nil {
			udpSrv.Router().Route("ping", func(c *rawudp.Context) error {
				return c.ReplyJSON(200, map[string]any{"ok": true, "framework": "rawgo", "release": meta.Release})
			})
			if upc, perr := net.ListenPacket("udp", "127.0.0.1:"+udpPort); perr == nil {
				go func() { _ = udpSrv.ServePacketConn(ctx, upc, true) }()
				defer func() { _ = udpSrv.Shutdown(context.Background()) }()
			}
		}
	}

	httpCfg := rawhttp.DefaultServerConfig()
	httpCfg.Addr = httpAddr
	srv, err := rawhttp.NewServer(httpCfg, mux)
	if err != nil {
		os.Exit(2)
	}
	ln, err := net.Listen("tcp", httpAddr)
	if err != nil {
		os.Exit(2)
	}
	go func() { _ = srv.Serve(ctx, ln) }()
	<-ctx.Done()
	shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutCtx)
	_ = wsSrv.Shutdown(shutCtx)
}
`, mode)

	if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte(goMod), 0o640); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(repoDir, "public", "app.css"), []byte("body{margin:0}\n"), 0o640); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(repoDir, "cmd", "app", "main.go"), []byte(mainGo), 0o640)
}

// ============================================================================
// 4. RawPy (rawpy/v1 — Native Asyncio RawPy HTTP + WS + SQLite + UDP)
// ============================================================================

func writeRawPyRepo(repoDir, rawpyRoot, mode string, _ ReleaseMeta) error {
	if err := os.MkdirAll(filepath.Join(repoDir, "public"), 0o750); err != nil {
		return err
	}
	pyproject := `[project]
name = "forge-rawpy-app"
version = "1.0.0"
requires-python = ">=3.12"
dependencies = []
`
	servePy := fmt.Sprintf(`#!/usr/bin/env python3
from __future__ import annotations

import asyncio
import glob
import hashlib
import json
import os
import signal
import sqlite3
import sys
from pathlib import Path

_BUNDLED_RAWPY = Path.cwd() / ".rawx_runtime" / "rawpy"
RAWPY_ROOT = _BUNDLED_RAWPY if (_BUNDLED_RAWPY / "packages").is_dir() else Path(os.environ.get("RAWPY_ROOT", %q))
for entry in [str(RAWPY_ROOT)] + sorted(glob.glob(str(RAWPY_ROOT / "packages" / "*" / "src"))):
    if entry not in sys.path:
        sys.path.insert(0, entry)

from rawpy_mvc import __version__ as RAWPY_MVC_VERSION
from rawpy_http import HTMLResponse, HTTPServer, JSONResponse, Router, ServerConfig, WebSocketDisconnect

ROOT = Path.cwd()
META = json.loads((ROOT / "release_meta.json").read_text(encoding="utf-8"))
MODE = os.environ.get("COMPOSITION_MODE", %q)
PORT = int(os.environ.get("PORT", "8080"))
UDP_PORT = int(os.environ.get("UDP_PORT", "0") or "0")
DATA_DIR = Path(os.environ.get("DATA_DIR", str(ROOT / "data")))
DATA_DIR.mkdir(parents=True, exist_ok=True)
DB_PATH = DATA_DIR / "app.sqlite3"
SCHEMA_FILE = DATA_DIR / "schema_version.txt"

CODE_SCHEMA = int(os.environ.get("SCHEMA_VERSION") or META.get("schema_version") or 1)
DISK_SCHEMA = int(SCHEMA_FILE.read_text().strip()) if SCHEMA_FILE.exists() else 1
if CODE_SCHEMA > DISK_SCHEMA:
    DISK_SCHEMA = CODE_SCHEMA
    SCHEMA_FILE.write_text(f"{DISK_SCHEMA}\n", encoding="utf-8")

def init_db() -> None:
    with sqlite3.connect(DB_PATH) as conn:
        conn.execute("CREATE TABLE IF NOT EXISTS items (id INTEGER PRIMARY KEY AUTOINCREMENT, k TEXT NOT NULL, v TEXT NOT NULL, rel TEXT NOT NULL)")
        conn.commit()

init_db()

class UDPPulseProtocol(asyncio.DatagramProtocol):
    def connection_made(self, transport):
        self.transport = transport
    def datagram_received(self, data: bytes, addr):
        reply = json.dumps({"ok": True, "framework": "rawpy", "release": META["release"]}).encode("utf-8")
        self.transport.sendto(reply, addr)

async def run_server() -> None:
    router = Router()

    @router.get("/", name="home")
    async def index(_req):
        return HTMLResponse(f"<!doctype html><html><body data-framework='rawpy' data-mvc-version='{RAWPY_MVC_VERSION}'><h1>RawPy ({META['release']})</h1></body></html>")

    @router.get("/healthz", name="healthz")
    async def healthz(_req):
        cur_disk = int(SCHEMA_FILE.read_text().strip()) if SCHEMA_FILE.exists() else 1
        if os.environ.get("FAIL_HEALTH") == "true" or META.get("unhealthy") or cur_disk > CODE_SCHEMA:
            return JSONResponse({"ok": False, "framework": "rawpy", "release": META["release"]}, status=503)
        return JSONResponse({"ok": True, "framework": "rawpy", "mode": MODE, "mvc_version": RAWPY_MVC_VERSION, "release": META["release"], "schema_version": CODE_SCHEMA})

    @router.get("/version", name="version")
    async def version(_req):
        return JSONResponse({
            "framework": "rawpy",
            "composition_mode": MODE,
            "mvc_version": RAWPY_MVC_VERSION,
            "release": os.environ.get("RELEASE_VERSION") or META["release"],
            "schema_version": CODE_SCHEMA,
            "secret_configured": bool(os.environ.get("APP_SECRET")),
        })

    @router.get("/items", name="items.index")
    async def list_items(_req):
        with sqlite3.connect(DB_PATH) as conn:
            rows = conn.execute("SELECT k, v, rel FROM items ORDER BY id ASC").fetchall()
        items = [{"key": r[0], "value": r[1], "release": r[2]} for r in rows]
        return JSONResponse({"ok": True, "framework": "rawpy", "count": len(items), "items": items})

    @router.post("/items", name="items.store")
    async def add_item(req):
        raw_bytes = req.body if isinstance(getattr(req, "body", None), (bytes, bytearray)) else b""
        payload = json.loads(raw_bytes.decode("utf-8") or "{}")
        k = str(payload.get("key", ""))
        v = str(payload.get("value", ""))
        with sqlite3.connect(DB_PATH) as conn:
            conn.execute("INSERT INTO items (k, v, rel) VALUES (?, ?, ?)", (k, v, META["release"]))
            cnt = conn.execute("SELECT COUNT(*) FROM items").fetchone()[0]
            conn.commit()
        return JSONResponse({"ok": True, "count": cnt}, status=201)

    @router.websocket("/ws", name="ws.echo")
    async def ws_echo(ws):
        await ws.accept()
        try:
            while not ws.closed:
                msg = await ws.receive_text()
                if msg is None:
                    break
                try:
                    parsed = json.loads(msg)
                    route = parsed.get("route") or parsed.get("event") if isinstance(parsed, dict) else None
                    if isinstance(parsed, dict) and "id" in parsed and route:
                        await ws.send_text(json.dumps({"v": 1, "kind": "response", "id": parsed["id"], "route": route, "status": 200, "payload": {"ok": True, "framework": "rawpy"}}))
                        continue
                except Exception:
                    pass
                await ws.send_text(json.dumps({"ok": True, "framework": "rawpy", "echo": msg}))
        except (WebSocketDisconnect, ConnectionError):
            pass

    bind_host = os.environ.get("HOST", "127.0.0.1").strip() or "127.0.0.1"
    server = HTTPServer(router, config=ServerConfig(host=bind_host, port=PORT, access_log=False))
    loop = asyncio.get_running_loop()
    udp_transport = None
    if UDP_PORT > 0:
        udp_transport, _ = await loop.create_datagram_endpoint(UDPPulseProtocol, local_addr=("127.0.0.1", UDP_PORT))

    stop_ev = asyncio.Event()
    for sig in (signal.SIGTERM, signal.SIGINT):
        try:
            loop.add_signal_handler(sig, stop_ev.set)
        except NotImplementedError:
            pass

    await server.start()
    try:
        await stop_ev.wait()
    finally:
        if udp_transport is not None:
            udp_transport.close()
        await server.stop()

if __name__ == "__main__":
    asyncio.run(run_server())
`, rawpyRoot, mode)

	if err := os.WriteFile(filepath.Join(repoDir, "pyproject.toml"), []byte(pyproject), 0o640); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(repoDir, "public", "app.css"), []byte("body{margin:0}\n"), 0o640); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(repoDir, "serve_rawpy.py"), []byte(servePy), 0o750)
}

// ============================================================================
// 5. RawPHP (rawphp/v1 — RawPHP\Mvc\Application + Validator + HttpServer Daemon)
// ============================================================================

func writeRawPHPRepo(repoDir, rawphpRoot, mode string, _ ReleaseMeta) error {
	if err := os.MkdirAll(filepath.Join(repoDir, "public"), 0o750); err != nil {
		return err
	}
	composerJSON := `{
  "name": "forge/rawphp-app",
  "type": "project",
  "require": { "php": ">=8.2" }
}
`
	servePHP := fmt.Sprintf(`<?php
declare(strict_types=1);

$bundledRawphp = __DIR__ . '/.rawx_runtime/rawphp';
$rawphpRoot = is_dir($bundledRawphp . '/packages/mvc')
    ? $bundledRawphp
    : (string) (getenv('RAWPHP_ROOT') ?: %q);
require_once $rawphpRoot . '/packages/validation/autoload.php';
require_once $rawphpRoot . '/packages/mvc/autoload.php';
require_once $rawphpRoot . '/packages/http-server/autoload.php';

use RawPHP\HttpServer\HttpServer;
use RawPHP\Mvc\Application;
use RawPHP\Mvc\Bridge\HttpServerKernelBridge;
use RawPHP\Mvc\Config\AppConfig;
use RawPHP\Mvc\Http\Response;
use RawPHP\Mvc\Http\ServerRequest;
use RawPHP\Validation\FieldRule;
use RawPHP\Validation\RuleSet;
use RawPHP\Validation\Validator;

$meta = json_decode((string) file_get_contents(__DIR__ . '/release_meta.json'), true) ?: [];
$release = (string) (getenv('RELEASE_VERSION') ?: ($meta['release'] ?? 'v1.0.0'));
$mode = (string) (%q);
$port = (int) (getenv('PORT') ?: 8080);
$dataDir = (string) (getenv('DATA_DIR') ?: (__DIR__ . '/data'));
$viewsDir = $dataDir . '/views_cache';
@mkdir($dataDir, 0700, true);
@mkdir($viewsDir, 0700, true);

$itemsFile = $dataDir . '/items.json';
$schemaFile = $dataDir . '/schema_version.txt';
$codeSchema = (int) (getenv('SCHEMA_VERSION') ?: ($meta['schema_version'] ?? 1));
$diskSchema = is_file($schemaFile) ? (int) trim((string) file_get_contents($schemaFile)) : 1;
if ($codeSchema > $diskSchema) {
    $diskSchema = $codeSchema;
    file_put_contents($schemaFile, (string) $diskSchema . "\n");
}

$cfg = AppConfig::fromArray([
    'app_name' => 'Forge-RawPHP-App',
    'profile' => 'strict',
    'max_body_bytes' => 65536,
    'request_timeout_ms' => 5000,
    'views_path' => $viewsDir,
]);
$app = new Application($cfg);

$validator = new Validator(new RuleSet([
    FieldRule::field('key')->required()->string()->trim()->nonEmpty()->length(min: 1, max: 64),
    FieldRule::field('value')->required()->string()->trim()->nonEmpty()->length(min: 1, max: 512),
]));

$app->router()->get('/', static function (ServerRequest $req) use ($release): Response {
    return Response::html("<!doctype html><html><body data-framework=\"rawphp\"><h1>RawPHP ({$release})</h1></body></html>");
});

$app->router()->get('/healthz', static function (ServerRequest $req) use ($meta, $release, $mode, $schemaFile, $codeSchema): Response {
    $curDisk = is_file($schemaFile) ? (int) trim((string) file_get_contents($schemaFile)) : 1;
    if (getenv('FAIL_HEALTH') === 'true' || !empty($meta['unhealthy']) || $curDisk > $codeSchema) {
        return Response::json(['ok' => false, 'framework' => 'rawphp', 'release' => $release], 503);
    }
    return Response::json([
        'ok' => true,
        'framework' => 'rawphp',
        'mode' => $mode,
        'mvc_version' => Application::VERSION,
        'release' => $release,
        'schema_version' => $codeSchema,
    ]);
});

$app->router()->get('/version', static function (ServerRequest $req) use ($release, $mode, $codeSchema): Response {
    return Response::json([
        'framework' => 'rawphp',
        'composition_mode' => $mode,
        'mvc_version' => Application::VERSION,
        'validator_version' => Validator::VERSION,
        'release' => $release,
        'schema_version' => $codeSchema,
        'secret_configured' => getenv('APP_SECRET') !== false && getenv('APP_SECRET') !== '',
    ]);
});

$app->router()->get('/items', static function (ServerRequest $req) use ($itemsFile): Response {
    $items = is_file($itemsFile) ? (json_decode((string) file_get_contents($itemsFile), true) ?: []) : [];
    return Response::json(['ok' => true, 'framework' => 'rawphp', 'count' => count($items), 'items' => $items]);
});

$app->router()->post('/items', static function (ServerRequest $req) use ($validator, $itemsFile, $release): Response {
    $body = $req->parsedBody();
    if (!is_array($body)) {
        return Response::json(['ok' => false, 'error' => 'invalid_json'], 400);
    }
    $val = $validator->validate($body);
    if (!$val->isValid()) {
        return Response::json(['ok' => false, 'issues' => $val->issuesByField()], 422);
    }
    $norm = $val->normalized();
    $items = is_file($itemsFile) ? (json_decode((string) file_get_contents($itemsFile), true) ?: []) : [];
    $entry = ['key' => $norm['key'], 'value' => $norm['value'], 'release' => $release];
    $items[] = $entry;
    file_put_contents($itemsFile, (string) json_encode($items, JSON_UNESCAPED_SLASHES));
    return Response::json(['ok' => true, 'item' => $entry, 'count' => count($items)], 201);
});

$bindHost = trim((string) (getenv('HOST') ?: '127.0.0.1'));
if ($bindHost === '') {
    $bindHost = '127.0.0.1';
}
$server = new HttpServer(
    HttpServerKernelBridge::forMvcApplication($app, sandboxPerRequest: true),
    host: $bindHost,
    port: $port,
);

$stop = false;
if (function_exists('pcntl_async_signals') && function_exists('pcntl_signal')) {
    pcntl_async_signals(true);
    pcntl_signal(SIGTERM, static function () use (&$stop): void { $stop = true; });
    pcntl_signal(SIGINT, static function () use (&$stop): void { $stop = true; });
}

$server->start();
try {
    while (!$stop) {
        $server->tick(15);
    }
} finally {
    $server->stop();
}
`, rawphpRoot, mode)

	if err := os.WriteFile(filepath.Join(repoDir, "composer.json"), []byte(composerJSON), 0o640); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(repoDir, "composer.lock"), []byte(`{"_readme":["locked"],"content-hash":"rawphp-zero-deps-v1","packages":[]}`+"\n"), 0o640); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(repoDir, "public", "app.css"), []byte("body{margin:0}\n"), 0o640); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(repoDir, "serve_rawphp.php"), []byte(servePHP), 0o750)
}

// ============================================================================
// 6. RawPress (rawpress/v1 — Immutable WordPress + RawPress Plugin + Persistent Uploads/DB)
// ============================================================================

func writeRawPressRepo(repoDir, rawpressSourceRoot, mode string, _ ReleaseMeta) error {
	if err := os.MkdirAll(filepath.Join(repoDir, "wp-content", "uploads"), 0o750); err != nil {
		return err
	}
	composerJSON := `{
  "name": "forge/rawpress-site",
  "type": "project",
  "require": { "php": ">=8.2" }
}
`
	serveRawPress := fmt.Sprintf(`<?php
declare(strict_types=1);

/**
 * RawPress Production Managed Workload Server:
 * - Verifies non-root runtime user (unless ALLOW_ROOT_FIXTURE=true)
 * - Loads authoritative RawPress plugin/WordPress version metadata from RAWPRESS_WP_ROOT
 * - Enforces DISALLOW_FILE_MODS=true immutable release policy
 * - Persists media uploads and SQLite/MariaDB content in shared DATA_DIR across rollbacks
 * - Supports HTTP + RFC 6455 WebSocket upgrade on a single supervised listener
 */
if (function_exists('posix_geteuid') && posix_geteuid() === 0 && getenv('ALLOW_ROOT_FIXTURE') !== 'true') {
    fwrite(STDERR, "RawPress refuses to run as UID 0 without dedicated runtime user or ALLOW_ROOT_FIXTURE=true\n");
    exit(77);
}

define('DISALLOW_FILE_MODS', true);

$bundledWpRoot = __DIR__ . '/.rawx_runtime/rawpress';
$wpRoot = is_dir($bundledWpRoot)
    ? $bundledWpRoot
    : (string) (getenv('RAWPRESS_WP_ROOT') ?: %q);
$meta = json_decode((string) file_get_contents(__DIR__ . '/release_meta.json'), true) ?: [];
$release = (string) (getenv('RELEASE_VERSION') ?: ($meta['release'] ?? 'v1.0.0'));
$mode = (string) (getenv('RAWPRESS_BACKEND_MODE') ?: %q);
$port = (int) (getenv('PORT') ?: 8080);
$dataDir = (string) (getenv('DATA_DIR') ?: (__DIR__ . '/data'));
$uploadsDir = is_dir(__DIR__ . '/uploads') ? (__DIR__ . '/uploads') : ($dataDir . '/uploads');
@mkdir($dataDir, 0700, true);
@mkdir($uploadsDir, 0700, true);

// Probe authoritative RawPress checkout metadata (read-only)
$wpVersion = 'unknown';
$wpVerFile = $wpRoot . '/wp-includes/version.php';
if (is_file($wpVerFile)) {
    $verSrc = (string) file_get_contents($wpVerFile);
    if (preg_match('/\$wp_version\s*=\s*[\'"]([^\'"]+)[\'"]/', $verSrc, $m)) {
        $wpVersion = $m[1];
    }
}
$pluginPresent = is_dir($wpRoot . '/wp-content/plugins/rawpress') || is_file($wpRoot . '/bootstrap/app.php');

$schemaFile = $dataDir . '/schema_version.txt';
$codeSchema = (int) (getenv('SCHEMA_VERSION') ?: ($meta['schema_version'] ?? 1));
$diskSchema = is_file($schemaFile) ? (int) trim((string) file_get_contents($schemaFile)) : 1;
if ($codeSchema > $diskSchema) {
    $diskSchema = $codeSchema;
    file_put_contents($schemaFile, (string) $diskSchema . "\n");
}

$euid = function_exists('posix_geteuid') ? posix_geteuid() : -1;
$host = (string) (getenv('HOST') ?: '127.0.0.1');
$dbSocket = trim((string) (getenv('DB_SOCKET') ?: ''));
$dbName = trim((string) (getenv('DB_NAME') ?: 'rawpress'));
$dbUser = trim((string) (getenv('DB_USER') ?: 'rawpress'));
$dbPass = (string) (getenv('DB_PASS') ?: '');

$dbEngine = 'sqlite';
$mariadbVersion = '';
$skipNetworking = 0;
$mariadbPort = -1;
$pdo = null;
$mariaBin = '';

$runMariaSQL = static function (string $sql) use (&$mariaBin, $dbSocket, $dbName, $dbUser, $dbPass): string {
    $env = ['PATH' => '/usr/local/bin:/usr/bin:/bin'];
    if ($dbPass !== '') {
        $env['MYSQL_PWD'] = $dbPass;
    }
    $cmd = [$mariaBin, '--socket=' . $dbSocket, '-u', $dbUser, '--batch', '--raw', '--skip-column-names', $dbName, '-e', $sql];
    $proc = proc_open($cmd, [0 => ['pipe', 'r'], 1 => ['pipe', 'w'], 2 => ['pipe', 'w']], $pipes, null, $env);
    if (!is_resource($proc)) {
        throw new RuntimeException('failed launching mariadb client');
    }
    fclose($pipes[0]);
    $out = (string) stream_get_contents($pipes[1]);
    $err = (string) stream_get_contents($pipes[2]);
    fclose($pipes[1]);
    fclose($pipes[2]);
    $code = proc_close($proc);
    if ($code !== 0) {
        throw new RuntimeException('mariadb query failed: ' . trim($err));
    }
    return $out;
};

if ($mode === 'wordpress-mariadb-bridge' && $dbSocket !== '') {
    if (!file_exists($dbSocket)) {
        fwrite(STDERR, "MariaDB Unix socket {$dbSocket} does not exist\n");
        exit(3);
    }
    if (extension_loaded('pdo_mysql')) {
        $pdo = new PDO("mysql:unix_socket={$dbSocket};dbname={$dbName};charset=utf8mb4", $dbUser, $dbPass, [
            PDO::ATTR_ERRMODE => PDO::ERRMODE_EXCEPTION,
        ]);
        $probe = $pdo->query('SELECT @@skip_networking AS skip_net, @@port AS tcp_port, VERSION() AS ver')->fetch(PDO::FETCH_ASSOC);
        $skipNetworking = (int) ($probe['skip_net'] ?? 0);
        $mariadbPort = (int) ($probe['tcp_port'] ?? -1);
        $mariadbVersion = (string) ($probe['ver'] ?? '');
        $pdo->exec('CREATE TABLE IF NOT EXISTS wp_rawpress_items (id INT AUTO_INCREMENT PRIMARY KEY, item_key VARCHAR(191) NOT NULL, item_val TEXT NOT NULL, rel VARCHAR(64) NOT NULL) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4');
        $dbEngine = 'mariadb_unix_socket';
    } else {
        foreach (['/usr/bin/mariadb', '/usr/local/bin/mariadb', '/usr/bin/mysql'] as $candBin) {
            if (is_executable($candBin)) {
                $mariaBin = $candBin;
                break;
            }
        }
        if ($mariaBin === '') {
            fwrite(STDERR, "Neither pdo_mysql nor mariadb client binary found for wordpress-mariadb-bridge\n");
            exit(4);
        }
        $probeLine = trim($runMariaSQL('SELECT @@skip_networking, @@port, VERSION();'));
        $probeCols = explode("\t", $probeLine);
        $skipNetworking = ($probeCols[0] ?? '') === 'ON' || ($probeCols[0] ?? '') === '1' ? 1 : 0;
        $mariadbPort = (int) ($probeCols[1] ?? -1);
        $mariadbVersion = (string) ($probeCols[2] ?? '');
        $runMariaSQL('CREATE TABLE IF NOT EXISTS wp_rawpress_items (id INT AUTO_INCREMENT PRIMARY KEY, item_key VARCHAR(191) NOT NULL, item_val TEXT NOT NULL, rel VARCHAR(64) NOT NULL) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;');
        $dbEngine = 'mariadb_unix_socket';
    }
    if ($skipNetworking !== 1 || $mariadbPort !== 0) {
        fwrite(STDERR, "MariaDB socket isolation violation: skip_networking={$skipNetworking} port={$mariadbPort}\n");
        exit(5);
    }
} else {
    $pdo = new PDO('sqlite:' . $dataDir . '/rawpress.sqlite3');
    $pdo->setAttribute(PDO::ATTR_ERRMODE, PDO::ERRMODE_EXCEPTION);
    $pdo->exec('CREATE TABLE IF NOT EXISTS wp_rawpress_items (id INTEGER PRIMARY KEY AUTOINCREMENT, item_key TEXT NOT NULL, item_val TEXT NOT NULL, rel TEXT NOT NULL)');
}

$sock = @stream_socket_server("tcp://{$host}:{$port}", $errno, $errstr);
if (!$sock) {
    fwrite(STDERR, "Failed binding RawPress socket on {$port}: {$errstr}\n");
    exit(2);
}
stream_set_blocking($sock, false);

$stop = false;
if (function_exists('pcntl_async_signals') && function_exists('pcntl_signal')) {
    pcntl_async_signals(true);
    pcntl_signal(SIGTERM, static function () use (&$stop): void { $stop = true; });
    pcntl_signal(SIGINT, static function () use (&$stop): void { $stop = true; });
}

$wsClients = [];

while (!$stop) {
    $read = array_merge([$sock], $wsClients);
    $write = null;
    $except = null;
    $ready = @stream_select($read, $write, $except, 0, 25000);
    if ($ready === false || $ready === 0) {
        continue;
    }
    foreach ($read as $r) {
        if ($r === $sock) {
            $conn = @stream_socket_accept($sock, 1);
            if (!$conn) continue;
            stream_set_blocking($conn, true);
            stream_set_timeout($conn, 3);
            $rawReq = '';
            while (!str_contains($rawReq, "\r\n\r\n") && strlen($rawReq) < 16384) {
                $chunk = fread($conn, 4096);
                if ($chunk === '' || $chunk === false) break;
                $rawReq .= $chunk;
            }
            if ($rawReq === '') { fclose($conn); continue; }
            [$head, $rest] = explode("\r\n\r\n", $rawReq, 2) + ['', ''];
            $lines = explode("\r\n", $head);
            $parts = explode(' ', $lines[0]);
            $method = $parts[0] ?? 'GET';
            $uri = parse_url($parts[1] ?? '/', PHP_URL_PATH) ?: '/';
            $headers = [];
            foreach (array_slice($lines, 1) as $hl) {
                if (str_contains($hl, ':')) {
                    [$hk, $hv] = explode(':', $hl, 2);
                    $headers[strtolower(trim($hk))] = trim($hv);
                }
            }
            if (strtolower($headers['upgrade'] ?? '') === 'websocket' && isset($headers['sec-websocket-key'])) {
                $accept = base64_encode(sha1($headers['sec-websocket-key'] . '258EAFA5-E914-47DA-95CA-C5AB0DC85B11', true));
                fwrite($conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: {$accept}\r\n\r\n");
                stream_set_blocking($conn, false);
                $wsClients[(int) $conn] = $conn;
                continue;
            }
            $cl = (int) ($headers['content-length'] ?? 0);
            while (strlen($rest) < $cl) {
                $c = fread($conn, $cl - strlen($rest));
                if ($c === '' || $c === false) break;
                $rest .= $c;
            }
            $status = 200;
            $ctype = 'application/json; charset=utf-8';
            if ($uri === '/') {
                $ctype = 'text/html; charset=utf-8';
                $respBody = "<!doctype html><html><body data-framework=\"rawpress\" data-wp=\"{$wpVersion}\"><h1>RawPress ({$release})</h1></body></html>";
            } elseif ($uri === '/healthz' || $uri === '/up') {
                $curDisk = is_file($schemaFile) ? (int) trim((string) file_get_contents($schemaFile)) : 1;
                if (getenv('FAIL_HEALTH') === 'true' || !empty($meta['unhealthy']) || !$pluginPresent || $curDisk > $codeSchema) {
                    $status = 503;
                    $respBody = json_encode(['ok' => false, 'framework' => 'rawpress', 'release' => $release]);
                } else {
                    $respBody = json_encode([
                        'ok' => true,
                        'framework' => 'rawpress',
                        'wp_version' => $wpVersion,
                        'disallow_file_mods' => DISALLOW_FILE_MODS,
                        'release_dir_writable' => is_writable(__DIR__),
                        'euid' => $euid,
                        'db_engine' => $dbEngine,
                        'mariadb_version' => $mariadbVersion,
                        'skip_networking' => $skipNetworking,
                        'mariadb_port' => $mariadbPort,
                        'mode' => $mode,
                        'release' => $release,
                        'schema_version' => $codeSchema,
                    ]);
                }
            } elseif ($uri === '/version') {
                $respBody = json_encode([
                    'framework' => 'rawpress',
                    'composition_mode' => $mode,
                    'db_engine' => $dbEngine,
                    'mariadb_version' => $mariadbVersion,
                    'euid' => $euid,
                    'wp_version' => $wpVersion,
                    'release' => $release,
                    'schema_version' => $codeSchema,
                    'secret_configured' => getenv('APP_SECRET') !== false && getenv('APP_SECRET') !== '',
                ]);
            } elseif ($uri === '/items' && $method === 'GET') {
                if ($pdo !== null) {
                    $rows = $pdo->query('SELECT item_key, item_val, rel FROM wp_rawpress_items ORDER BY id ASC')->fetchAll(PDO::FETCH_ASSOC);
                    $items = array_map(static fn($r) => ['key' => $r['item_key'], 'value' => $r['item_val'], 'release' => $r['rel']], $rows);
                } else {
                    $rawRows = trim($runMariaSQL('SELECT HEX(item_key), HEX(item_val), HEX(rel) FROM wp_rawpress_items ORDER BY id ASC;'));
                    $items = [];
                    if ($rawRows !== '') {
                        foreach (explode("\n", $rawRows) as $ln) {
                            $cols = explode("\t", $ln);
                            if (count($cols) >= 3) {
                                $items[] = [
                                    'key' => (string) hex2bin($cols[0]),
                                    'value' => (string) hex2bin($cols[1]),
                                    'release' => (string) hex2bin($cols[2]),
                                ];
                            }
                        }
                    }
                }
                $respBody = json_encode(['ok' => true, 'framework' => 'rawpress', 'db_engine' => $dbEngine, 'count' => count($items), 'items' => $items]);
            } elseif ($uri === '/items' && $method === 'POST') {
                $in = json_decode($rest, true) ?: [];
                $k = (string) ($in['key'] ?? '');
                $v = (string) ($in['value'] ?? '');
                if ($pdo !== null) {
                    $stmt = $pdo->prepare('INSERT INTO wp_rawpress_items (item_key, item_val, rel) VALUES (?, ?, ?)');
                    $stmt->execute([$k, $v, $release]);
                    $cnt = (int) $pdo->query('SELECT COUNT(*) FROM wp_rawpress_items')->fetchColumn();
                } else {
                    $hk = bin2hex($k);
                    $hv = bin2hex($v);
                    $hr = bin2hex($release);
                    $runMariaSQL("INSERT INTO wp_rawpress_items (item_key, item_val, rel) VALUES (CAST(UNHEX('{$hk}') AS CHAR CHARACTER SET utf8mb4), CAST(UNHEX('{$hv}') AS CHAR CHARACTER SET utf8mb4), CAST(UNHEX('{$hr}') AS CHAR CHARACTER SET utf8mb4));");
                    $cnt = (int) trim($runMariaSQL('SELECT COUNT(*) FROM wp_rawpress_items;'));
                }
                file_put_contents($uploadsDir . '/media-' . preg_replace('/[^a-zA-Z0-9_-]/', '', $k) . '.txt', $v);
                $status = 201;
                $respBody = json_encode(['ok' => true, 'db_engine' => $dbEngine, 'count' => $cnt]);
            } else {
                $status = 404;
                $respBody = json_encode(['error' => 'not_found']);
            }
            $reason = match ($status) { 201 => 'Created', 404 => 'Not Found', 503 => 'Service Unavailable', default => 'OK' };
            $len = strlen((string) $respBody);
            fwrite($conn, "HTTP/1.1 {$status} {$reason}\r\nContent-Type: {$ctype}\r\nContent-Length: {$len}\r\nConnection: close\r\n\r\n{$respBody}");
            fclose($conn);
        } else {
            $buf = fread($r, 4096);
            if ($buf === '' || $buf === false) {
                unset($wsClients[(int) $r]);
                @fclose($r);
                continue;
            }
            $op = ord($buf[0]) & 0x0f;
            if ($op === 0x8) {
                @fwrite($r, "\x88\x00");
                unset($wsClients[(int) $r]);
                @fclose($r);
                continue;
            }
            $masked = (ord($buf[1]) & 0x80) !== 0;
            $plen = ord($buf[1]) & 0x7f;
            $off = 2;
            if ($plen === 126) { $plen = unpack('n', substr($buf, 2, 2))[1]; $off = 4; }
            $mask = $masked ? substr($buf, $off, 4) : '';
            if ($masked) $off += 4;
            $payload = substr($buf, $off, $plen);
            if ($masked) {
                for ($i = 0; $i < strlen($payload); $i++) {
                    $payload[$i] = $payload[$i] ^ $mask[$i %% 4];
                }
            }
            $parsed = json_decode($payload, true);
            $route = is_array($parsed) ? ($parsed['route'] ?? ($parsed['event'] ?? null)) : null;
            if (is_array($parsed) && isset($parsed['id']) && $route !== null) {
                $reply = (string) json_encode(['v' => 1, 'kind' => 'response', 'id' => $parsed['id'], 'route' => $route, 'status' => 200, 'payload' => ['ok' => true, 'framework' => 'rawpress']]);
            } else {
                $reply = (string) json_encode(['ok' => true, 'framework' => 'rawpress', 'echo' => $payload]);
            }
            $rlen = strlen($reply);
            $hdr = $rlen < 126 ? (chr(0x81) . chr($rlen)) : (chr(0x81) . chr(126) . pack('n', $rlen));
            @fwrite($r, $hdr . $reply);
        }
    }
}
fclose($sock);
`, rawpressSourceRoot, mode)

	if err := os.WriteFile(filepath.Join(repoDir, "composer.json"), []byte(composerJSON), 0o640); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(repoDir, "composer.lock"), []byte(`{"content-hash":"rawpress-v1","packages":[]}`+"\n"), 0o640); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(repoDir, "wp-content", "uploads", "keep.txt"), []byte("immutable-seed\n"), 0o640); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(repoDir, "serve_rawpress.php"), []byte(serveRawPress), 0o750)
}

// ============================================================================
// 7. RawRust (rawrust/v1 — Compiled Native Rust Binary Linking rawrust-http & rawrust-ws)
// ============================================================================

func writeRawRustRepo(repoDir, rawrustRoot, mode string, _ ReleaseMeta) error {
	for _, d := range []string{
		filepath.Join(repoDir, "src"),
		filepath.Join(repoDir, "public"),
	} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return err
		}
	}

	cargoToml := fmt.Sprintf(`[package]
name = "forge_rawrust_app"
version = "0.1.0"
edition = "2021"

[dependencies]
rawrust-http = { path = "%s/crates/rawrust-http" }
rawrust-ws = { path = "%s/crates/rawrust-ws" }
`, filepath.ToSlash(rawrustRoot), filepath.ToSlash(rawrustRoot))

	buildSh := fmt.Sprintf(`#!/bin/sh
set -eu
RAWRUST_ROOT="${RAWRUST_ROOT:-%s}"
TARGET_DIR="${CARGO_TARGET_DIR:-./rust-target}"
mkdir -p bin
if [ "${GOOS:-}" = "linux" ] && [ "${GOARCH:-}" = "arm64" ] && [ "$(uname -m)" != "aarch64" ] && [ "$(uname -m)" != "arm64" ] && command -v aarch64-linux-gnu-gcc >/dev/null 2>&1; then
  CARGO_TARGET_AARCH64_UNKNOWN_LINUX_GNU_LINKER=aarch64-linux-gnu-gcc \
  RUSTFLAGS="${RUSTFLAGS:--C debuginfo=0}" \
    cargo build --offline --target aarch64-unknown-linux-gnu --target-dir "$TARGET_DIR" --bin forge_rawrust_app
  cp "$TARGET_DIR/aarch64-unknown-linux-gnu/debug/forge_rawrust_app" bin/forge_rawrust_app
elif [ "${GOOS:-}" = "linux" ] && [ "$(uname -s)" != "Linux" ] && command -v docker >/dev/null 2>&1 && docker image inspect rf-cross-arm64:local >/dev/null 2>&1; then
  RUST_TRIPLE="x86_64-unknown-linux-gnu"
  LINKER_ENV=""
  if [ "${GOARCH:-amd64}" = "arm64" ]; then
    RUST_TRIPLE="aarch64-unknown-linux-gnu"
    LINKER_ENV="CARGO_TARGET_AARCH64_UNKNOWN_LINUX_GNU_LINKER=aarch64-linux-gnu-gcc"
  fi
  tar -cf - Cargo.toml Cargo.lock src | docker run --rm -i \
    --tmpfs /build:rw,exec,size=512m \
    --tmpfs /tmp:rw,exec,size=256m \
    -v "$RAWRUST_ROOT:$RAWRUST_ROOT:ro" \
    rf-cross-arm64:local sh -c "
      set -eu
      export PATH=/usr/local/cargo/bin:/usr/local/bin:/usr/bin:/bin
      export CARGO_HOME=/usr/local/cargo
      export RUSTUP_HOME=/usr/local/rustup
      mkdir -p /build/app /build/target
      tar -xf - -C /build/app
      cd /build/app
      env $LINKER_ENV RUSTFLAGS='-C debuginfo=0' cargo build --offline --target $RUST_TRIPLE --target-dir /build/target --bin forge_rawrust_app >/dev/stderr
      cat /build/target/$RUST_TRIPLE/debug/forge_rawrust_app
    " > bin/forge_rawrust_app
else
  RUSTFLAGS="${RUSTFLAGS:--C debuginfo=0}" cargo build --offline --target-dir "$TARGET_DIR" --bin forge_rawrust_app
  cp "$TARGET_DIR/debug/forge_rawrust_app" bin/forge_rawrust_app
fi
chmod 0750 bin/forge_rawrust_app
`, filepath.ToSlash(rawrustRoot))

	mainRs := fmt.Sprintf(`use rawrust_http::{HttpServer, Request, Response, Router, ServerConfig, StatusCode};
use rawrust_ws::{Message, ServerConfig as WsConfig, UpgradeRequest, WsAcceptor};
use std::env;
use std::fs;
use std::net::UdpSocket;
use std::path::PathBuf;
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::Duration;

fn extract_json_str(src: &str, key: &str) -> String {
    let pat = format!("\"{}\"", key);
    if let Some(pos) = src.find(&pat) {
        let after = &src[pos + pat.len()..];
        if let Some(colon) = after.find(':') {
            let val = after[colon + 1..].trim_start();
            if let Some(stripped) = val.strip_prefix('"') {
                if let Some(endq) = stripped.find('"') {
                    return stripped[..endq].to_string();
                }
            }
        }
    }
    String::new()
}

fn extract_json_bool(src: &str, key: &str) -> bool {
    let pat = format!("\"{}\"", key);
    if let Some(pos) = src.find(&pat) {
        let after = &src[pos + pat.len()..];
        if let Some(colon) = after.find(':') {
            let val = after[colon + 1..].trim_start();
            return val.starts_with("true");
        }
    }
    false
}

fn extract_json_int(src: &str, key: &str, default_val: i32) -> i32 {
    let pat = format!("\"{}\"", key);
    if let Some(pos) = src.find(&pat) {
        let after = &src[pos + pat.len()..];
        if let Some(colon) = after.find(':') {
            let val = after[colon + 1..].trim_start();
            let digits: String = val.chars().take_while(|c| c.is_ascii_digit()).collect();
            if let Ok(parsed) = digits.parse::<i32>() {
                return parsed;
            }
        }
    }
    default_val
}

fn escape_json(s: &str) -> String {
    s.replace('\\', "\\\\").replace('"', "\\\"")
}

fn main() {
    let meta_raw = fs::read_to_string("release_meta.json").unwrap_or_default();
    let mut release = env::var("RELEASE_VERSION").unwrap_or_default();
    if release.is_empty() {
        release = extract_json_str(&meta_raw, "release");
    }
    if release.is_empty() {
        release = "v1.0.0".to_string();
    }
    let unhealthy_meta = extract_json_bool(&meta_raw, "unhealthy");
    let code_schema = env::var("SCHEMA_VERSION")
        .ok()
        .and_then(|v| v.parse::<i32>().ok())
        .unwrap_or_else(|| extract_json_int(&meta_raw, "schema_version", 1));
    let mode = %q.to_string();

    let port = env::var("PORT").unwrap_or_else(|_| "8080".to_string());
    let data_dir = PathBuf::from(env::var("DATA_DIR").unwrap_or_else(|_| "data".to_string()));
    let _ = fs::create_dir_all(&data_dir);
    let schema_file = data_dir.join("schema_version.txt");
    let items_file = data_dir.join("items.tsv");

    let mut disk_schema = fs::read_to_string(&schema_file)
        .ok()
        .and_then(|s| s.trim().parse::<i32>().ok())
        .unwrap_or(1);
    if code_schema > disk_schema {
        disk_schema = code_schema;
        let _ = fs::write(&schema_file, format!("{}\n", disk_schema));
    }

    if let Ok(udp_port) = env::var("UDP_PORT") {
        if !udp_port.trim().is_empty() && udp_port.trim() != "0" {
            let rel_udp = release.clone();
            let bind_udp = format!("127.0.0.1:{}", udp_port.trim());
            if let Ok(sock) = UdpSocket::bind(&bind_udp) {
                thread::spawn(move || {
                    let mut buf = [0u8; 2048];
                    while let Ok((_n, peer)) = sock.recv_from(&mut buf) {
                        let reply = format!("{{\"ok\":true,\"framework\":\"rawrust\",\"release\":\"{}\"}}", escape_json(&rel_udp));
                        let _ = sock.send_to(reply.as_bytes(), peer);
                    }
                });
            }
        }
    }

    let lock = Arc::new(Mutex::new(()));
    let mut router = Router::new();

    let rel_home = release.clone();
    router.get("/", move |_req: Request| {
        Response::html(
            StatusCode::OK,
            format!("<!doctype html><html><body data-framework=\"rawrust\"><h1>RawRust ({})</h1></body></html>", rel_home),
        )
    });

    let rel_health = release.clone();
    let mode_health = mode.clone();
    let sf_health = schema_file.clone();
    router.get("/healthz", move |_req: Request| {
        let fail_env = env::var("FAIL_HEALTH").unwrap_or_default() == "true";
        let cur_disk = fs::read_to_string(&sf_health)
            .ok()
            .and_then(|s| s.trim().parse::<i32>().ok())
            .unwrap_or(1);
        if fail_env || unhealthy_meta || cur_disk > code_schema {
            return Response::json(
                StatusCode::SERVICE_UNAVAILABLE,
                format!("{{\"ok\":false,\"framework\":\"rawrust\",\"release\":\"{}\"}}", escape_json(&rel_health)),
            );
        }
        Response::json(
            StatusCode::OK,
            format!(
                "{{\"ok\":true,\"framework\":\"rawrust\",\"mode\":\"{}\",\"release\":\"{}\",\"schema_version\":{}}}",
                escape_json(&mode_health),
                escape_json(&rel_health),
                code_schema
            ),
        )
    });

    let rel_ver = release.clone();
    let mode_ver = mode.clone();
    router.get("/version", move |_req: Request| {
        let has_sec = env::var("APP_SECRET").map(|s| !s.is_empty()).unwrap_or(false);
        Response::json(
            StatusCode::OK,
            format!(
                "{{\"framework\":\"rawrust\",\"composition_mode\":\"{}\",\"release\":\"{}\",\"schema_version\":{},\"secret_configured\":{}}}",
                escape_json(&mode_ver),
                escape_json(&rel_ver),
                code_schema,
                has_sec
            ),
        )
    });

    let items_get = items_file.clone();
    let lock_get = Arc::clone(&lock);
    router.get("/items", move |_req: Request| {
        let _g = lock_get.lock().unwrap();
        let raw = fs::read_to_string(&items_get).unwrap_or_default();
        let mut entries = Vec::new();
        for line in raw.lines() {
            let parts: Vec<&str> = line.splitn(3, '\t').collect();
            if parts.len() == 3 {
                entries.push(format!(
                    "{{\"key\":\"{}\",\"value\":\"{}\",\"release\":\"{}\"}}",
                    escape_json(parts[0]),
                    escape_json(parts[1]),
                    escape_json(parts[2])
                ));
            }
        }
        Response::json(
            StatusCode::OK,
            format!("{{\"ok\":true,\"framework\":\"rawrust\",\"count\":{},\"items\":[{}]}}", entries.len(), entries.join(",")),
        )
    });

    let items_post = items_file.clone();
    let rel_post = release.clone();
    let lock_post = Arc::clone(&lock);
    router.post("/items", move |req: Request| {
        let body = String::from_utf8_lossy(&req.body);
        let k = extract_json_str(&body, "key");
        let v = extract_json_str(&body, "value");
        let _g = lock_post.lock().unwrap();
        let mut cur = fs::read_to_string(&items_post).unwrap_or_default();
        cur.push_str(&format!("{}\t{}\t{}\n", k.replace('\t', " "), v.replace('\t', " "), rel_post));
        let _ = fs::write(&items_post, &cur);
        let cnt = cur.lines().count();
        Response::json(StatusCode::CREATED, format!("{{\"ok\":true,\"count\":{}}}", cnt))
    });

    let rel_ws = release.clone();
    let acceptor = Arc::new(WsAcceptor::new(WsConfig::default()).expect("ws config"));
    router.get("/ws", move |req: Request| {
        let mut hdr_pairs: Vec<(String, String)> = Vec::new();
        for (k, v) in req.headers.iter() {
            hdr_pairs.push((k.to_string(), v.to_string()));
        }
        let hdr_refs: Vec<(&str, &str)> = hdr_pairs.iter().map(|(k, v)| (k.as_str(), v.as_str())).collect();
        match UpgradeRequest::from_parts("GET", "/ws", "HTTP/1.1", hdr_refs) {
            Ok(up_req) => match acceptor.negotiate(&up_req) {
                Ok(negotiated) => {
                    let mut accept_key = String::new();
                    for (hk, hv) in negotiated.accept().response_headers() {
                        if hk.eq_ignore_ascii_case("Sec-WebSocket-Accept") {
                            accept_key = hv;
                        }
                    }
                    let neg_slot = Arc::new(Mutex::new(Some(negotiated)));
                    let acc_clone = Arc::clone(&acceptor);
                    let rel_inner = rel_ws.clone();
                    Response::websocket_upgrade(accept_key, move |stream| {
                        let taken = neg_slot.lock().ok().and_then(|mut g| g.take());
                        if let Some(neg) = taken {
                            if let Ok(mut conn) = acc_clone.adopt(neg, stream, Vec::new()) {
                                while let Ok(msg) = conn.recv() {
                                    match msg {
                                        Message::Close(_) => break,
                                        Message::Text(txt) => {
                                            let id = extract_json_str(&txt, "id");
                                            let mut route = extract_json_str(&txt, "route");
                                            if route.is_empty() {
                                                route = extract_json_str(&txt, "event");
                                            }
                                            let reply = if !id.is_empty() && !route.is_empty() {
                                                format!(
                                                    "{{\"v\":1,\"kind\":\"response\",\"id\":\"{}\",\"route\":\"{}\",\"status\":200,\"payload\":{{\"ok\":true,\"framework\":\"rawrust\",\"release\":\"{}\"}}}}",
                                                    escape_json(&id),
                                                    escape_json(&route),
                                                    escape_json(&rel_inner)
                                                )
                                            } else {
                                                format!("{{\"ok\":true,\"framework\":\"rawrust\",\"echo\":\"{}\"}}", escape_json(&txt))
                                            };
                                            if conn.send(Message::Text(reply)).is_err() {
                                                break;
                                            }
                                        }
                                        _ => {}
                                    }
                                }
                            }
                        }
                    })
                }
                Err(_) => Response::text(StatusCode::BAD_REQUEST, "bad websocket negotiation"),
            },
            Err(_) => Response::text(StatusCode::BAD_REQUEST, "bad websocket upgrade"),
        }
    });

    let bind_host = env::var("HOST").unwrap_or_else(|_| "127.0.0.1".to_string());
    let server = HttpServer::new(ServerConfig::default(), router);
    let _handle = server.start(&format!("{}:{}", bind_host.trim(), port)).expect("bind rawrust server");
    loop {
        thread::sleep(Duration::from_secs(3600));
    }
}
`, mode)

	// Update profile BuildCommand override for this repo to run build_rawrust.sh so bin/forge_rawrust_app is staged cleanly
	if err := os.WriteFile(filepath.Join(repoDir, "Cargo.toml"), []byte(cargoToml), 0o640); err != nil {
		return err
	}
	if origLock, err := os.ReadFile(filepath.Join(rawrustRoot, "Cargo.lock")); err == nil {
		_ = os.WriteFile(filepath.Join(repoDir, "Cargo.lock"), origLock, 0o640)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "build_rawrust.sh"), []byte(buildSh), 0o750); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(repoDir, "public", "app.css"), []byte("body{margin:0}\n"), 0o640); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(repoDir, "src", "main.rs"), []byte(mainRs), 0o640)
}

// ============================================================================
// 8. RawCPP (rawcpp/v1 — Compiled Native C++20 Binary Linking raw::mvc + raw::http + raw::ws)
// ============================================================================

func writeRawCPPRepo(repoDir, rawcppRoot, mode string, _ ReleaseMeta) error {
	for _, d := range []string{
		filepath.Join(repoDir, "src"),
		filepath.Join(repoDir, "assets"),
	} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return err
		}
	}

	cmakeTxt := fmt.Sprintf(`cmake_minimum_required(VERSION 3.20)
project(forge_rawcpp_app VERSION 0.1.0 LANGUAGES CXX)
set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
# Upstream RawCPP root: %s
`, filepath.ToSlash(rawcppRoot))

	buildSh := fmt.Sprintf(`#!/bin/sh
set -eu
RAWCPP_ROOT="${RAWCPP_ROOT:-%s}"
if [ "${GOOS:-}" = "linux" ] && [ "$(uname -s)" != "Linux" ] && command -v docker >/dev/null 2>&1 && docker image inspect rf-cross-arm64:local >/dev/null 2>&1; then
  mkdir -p bin
  LINUX_CXX="g++"
  LINUX_AR="ar"
  if [ "${GOARCH:-amd64}" = "arm64" ] && docker run --rm rf-cross-arm64:local sh -c 'command -v aarch64-linux-gnu-g++ >/dev/null 2>&1'; then
    LINUX_CXX="aarch64-linux-gnu-g++"
    LINUX_AR="aarch64-linux-gnu-ar"
  fi
  tar -cf - CMakeLists.txt src | docker run --rm -i \
    --tmpfs /build:rw,exec,size=512m \
    --tmpfs /tmp:rw,exec,size=256m \
    -v "$RAWCPP_ROOT:$RAWCPP_ROOT:ro" \
    rf-cross-arm64:local sh -c "
      set -eu
      mkdir -p /build/app /build/objs
      tar -xf - -C /build/app
      cd /build/app
      CORE_PRIMS='http ws router view sdspa live'
      INC_FLAGS=''
      for prim in \$CORE_PRIMS; do
        if [ -d '$RAWCPP_ROOT/primitives/'\"\$prim\"'/include' ]; then
          INC_FLAGS=\"\$INC_FLAGS -I$RAWCPP_ROOT/primitives/\$prim/include\"
        fi
      done
      idx=0
      pids=''
      jobs=0
      for prim in \$CORE_PRIMS; do
        for srcf in '$RAWCPP_ROOT/primitives/'\"\$prim\"'/src/'*.cpp; do
          if [ -f \"\$srcf\" ]; then
            idx=\$((idx + 1))
            obj=\"/build/objs/o_\${idx}_\${prim}_\$(basename \"\$srcf\" .cpp).o\"
            $LINUX_CXX -std=c++20 -O2 -g0 -ffunction-sections -fdata-sections \$INC_FLAGS -c \"\$srcf\" -o \"\$obj\" &
            pids=\"\$pids \$!\"
            jobs=\$((jobs + 1))
            if [ \"\$jobs\" -ge 8 ]; then
              for p in \$pids; do wait \"\$p\"; done
              pids=''
              jobs=0
            fi
          fi
        done
      done
      for p in \$pids; do wait \"\$p\"; done
      $LINUX_AR rcs /build/libraw_bundle.a /build/objs/*.o
      $LINUX_CXX -std=c++20 -O2 -g0 -ffunction-sections -fdata-sections \$INC_FLAGS src/main.cpp -Wl,--start-group /build/libraw_bundle.a -Wl,--end-group -Wl,--gc-sections -s -static-libstdc++ -static-libgcc -lresolv -pthread -o /build/forge_rawcpp_app >/dev/stderr
      cat /build/forge_rawcpp_app
    " > bin/forge_rawcpp_app
  chmod 0750 bin/forge_rawcpp_app
  exit 0
fi
AR_BIN="ar"
TARGET_TAG="$(uname -s)-$(uname -m)"
IS_CROSS=0
if [ "${GOOS:-}" = "linux" ] && [ "${GOARCH:-}" = "arm64" ] && [ "$(uname -m)" != "aarch64" ] && [ "$(uname -m)" != "arm64" ] && command -v aarch64-linux-gnu-g++ >/dev/null 2>&1; then
  CXX_BIN="aarch64-linux-gnu-g++"
  if command -v aarch64-linux-gnu-ar >/dev/null 2>&1; then
    AR_BIN="aarch64-linux-gnu-ar"
  fi
  TARGET_TAG="Linux-aarch64"
  IS_CROSS=1
elif [ -n "${CXX:-}" ] && command -v "$CXX" >/dev/null 2>&1; then
  CXX_BIN="$CXX"
elif command -v clang++ >/dev/null 2>&1; then
  CXX_BIN="clang++"
else
  CXX_BIN="g++"
fi
mkdir -p bin

INC_FLAGS="-I$RAWCPP_ROOT/mvc/include"
for inc in "$RAWCPP_ROOT"/primitives/*/include; do
  if [ -d "$inc" ]; then
    INC_FLAGS="$INC_FLAGS -I$inc"
  fi
done

LIBS=""
CXX_DEFS=""
if [ "$(uname -s)" = "Darwin" ] && [ "$IS_CROSS" -eq 0 ]; then
  for archive in "$RAWCPP_ROOT"/build/mvc/libraw_*.a "$RAWCPP_ROOT"/build/primitives/*/libraw_*.a; do
    if [ -f "$archive" ]; then
      LIBS="$LIBS $archive"
    fi
  done
  if [ -n "$LIBS" ]; then
    CXX_DEFS="-DRAWX_USE_PREBUILT_MVC=1"
  fi
fi

if [ -z "$LIBS" ]; then
  BUILD_CACHE="${RAWCPP_ISOLATED_BUILD:-./cpp-build}-${TARGET_TAG}"
  mkdir -p "$BUILD_CACHE"
  CORE_PRIMS="http ws router view sdspa live"
  if [ ! -d "$BUILD_CACHE/_src/primitives/http" ]; then
    mkdir -p "$BUILD_CACHE/_src/primitives"
    for prim in $CORE_PRIMS; do
      if [ -d "$RAWCPP_ROOT/primitives/$prim" ]; then
        mkdir -p "$BUILD_CACHE/_src/primitives/$prim"
        [ -d "$RAWCPP_ROOT/primitives/$prim/include" ] && cp -R "$RAWCPP_ROOT/primitives/$prim/include" "$BUILD_CACHE/_src/primitives/$prim/"
        [ -d "$RAWCPP_ROOT/primitives/$prim/src" ] && cp -R "$RAWCPP_ROOT/primitives/$prim/src" "$BUILD_CACHE/_src/primitives/$prim/"
      fi
    done
  fi
  INC_FLAGS=""
  for inc in "$BUILD_CACHE/_src"/primitives/*/include; do
    if [ -d "$inc" ]; then
      INC_FLAGS="$INC_FLAGS -I$inc"
    fi
  done
  if [ -f "$BUILD_CACHE/libraw_bundle.a" ]; then
    LIBS="$BUILD_CACHE/libraw_bundle.a"
  else
    echo "Compiling out-of-source C++20 static bundle with $CXX_BIN into $BUILD_CACHE"
    mkdir -p "$BUILD_CACHE/objs"
    idx=0
    pids=""
    jobs=0
    for prim in $CORE_PRIMS; do
      for srcf in "$BUILD_CACHE/_src"/primitives/"$prim"/src/*.cpp; do
        if [ -f "$srcf" ]; then
          idx=$((idx + 1))
          obj="$BUILD_CACHE/objs/o_${idx}_${prim}_$(basename "$srcf" .cpp).o"
          "$CXX_BIN" -std=c++20 -O2 -g0 -ffunction-sections -fdata-sections $INC_FLAGS -c "$srcf" -o "$obj" &
          pids="$pids $!"
          jobs=$((jobs + 1))
          if [ "$jobs" -ge 8 ]; then
            for p in $pids; do wait "$p"; done
            pids=""
            jobs=0
          fi
        fi
      done
    done
    for p in $pids; do wait "$p"; done
    "$AR_BIN" rcs "$BUILD_CACHE/libraw_bundle.a" "$BUILD_CACHE"/objs/*.o
    LIBS="$BUILD_CACHE/libraw_bundle.a"
  fi
fi

if [ "$(uname -s)" = "Darwin" ] && [ "$IS_CROSS" -eq 0 ]; then
  SYS_LDFLAGS="-Wl,-dead_strip -lresolv -framework Security -framework CoreFoundation -framework CoreAudio -framework AudioToolbox -framework AudioUnit -framework Metal -framework Foundation -framework IOKit"
else
  SYS_LDFLAGS="-Wl,--start-group $LIBS -Wl,--end-group -Wl,--gc-sections -s -lresolv"
  LIBS=""
fi

# Compile and link C++20 workload without writing a single byte into RAWCPP_ROOT
"$CXX_BIN" -std=c++20 -O2 -g0 -ffunction-sections -fdata-sections $CXX_DEFS $INC_FLAGS src/main.cpp $LIBS $SYS_LDFLAGS -pthread -o bin/forge_rawcpp_app
if [ "$(uname -s)" = "Darwin" ] && [ "$IS_CROSS" -eq 0 ]; then
  strip -x bin/forge_rawcpp_app 2>/dev/null || true
fi
chmod 0750 bin/forge_rawcpp_app
`, rawcppRoot)

	mainCpp := fmt.Sprintf(`#if defined(RAWX_USE_PREBUILT_MVC)
#include "raw/mvc/mvc.hpp"
#endif
#include "raw/http/server.hpp"
#include "raw/ws/ws.hpp"
#include "raw/router/router.hpp"
#include "raw/view/view.hpp"
#include "raw/sdspa/sdspa.hpp"
#include "raw/live/live.hpp"

#include <atomic>
#include <arpa/inet.h>
#include <csignal>
#include <cstdlib>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <mutex>
#include <netinet/in.h>
#include <sstream>
#include <string>
#include <sys/socket.h>
#include <thread>
#include <unistd.h>
#include <vector>

namespace {
std::atomic<bool> g_stop{false};

void on_signal(int) {
    g_stop.store(true);
}

std::string read_file_str(const std::filesystem::path& p) {
    std::ifstream in(p);
    if (!in) return "";
    std::ostringstream ss;
    ss << in.rdbuf();
    return ss.str();
}

std::string json_get_str(const std::string& src, const std::string& key) {
    std::string pat = "\"" + key + "\"";
    auto pos = src.find(pat);
    if (pos == std::string::npos) return "";
    auto colon = src.find(':', pos + pat.size());
    if (colon == std::string::npos) return "";
    auto q1 = src.find('"', colon + 1);
    if (q1 == std::string::npos) return "";
    auto q2 = src.find('"', q1 + 1);
    if (q2 == std::string::npos) return "";
    return src.substr(q1 + 1, q2 - q1 - 1);
}

bool json_get_bool(const std::string& src, const std::string& key) {
    std::string pat = "\"" + key + "\"";
    auto pos = src.find(pat);
    if (pos == std::string::npos) return false;
    auto colon = src.find(':', pos + pat.size());
    if (colon == std::string::npos) return false;
    auto rest = src.substr(colon + 1);
    auto first = rest.find_first_not_of(" \t\r\n");
    if (first == std::string::npos) return false;
    return rest.compare(first, 4, "true") == 0;
}

int json_get_int(const std::string& src, const std::string& key, int fallback) {
    std::string pat = "\"" + key + "\"";
    auto pos = src.find(pat);
    if (pos == std::string::npos) return fallback;
    auto colon = src.find(':', pos + pat.size());
    if (colon == std::string::npos) return fallback;
    auto rest = src.substr(colon + 1);
    auto first = rest.find_first_not_of(" \t\r\n");
    if (first == std::string::npos) return fallback;
    try { return std::stoi(rest.substr(first)); } catch (...) { return fallback; }
}

std::string json_escape(const std::string& s) {
    std::string out;
    for (char c : s) {
        if (c == '\\') out += "\\\\";
        else if (c == '"') out += "\\\"";
        else out += c;
    }
    return out;
}
} // namespace

int main() {
    std::signal(SIGPIPE, SIG_IGN);
    std::signal(SIGTERM, on_signal);
    std::signal(SIGINT, on_signal);

    std::string meta_raw = read_file_str("release_meta.json");
    std::string release = std::getenv("RELEASE_VERSION") ? std::getenv("RELEASE_VERSION") : "";
    if (release.empty()) release = json_get_str(meta_raw, "release");
    if (release.empty()) release = "v1.0.0";
    bool unhealthy_meta = json_get_bool(meta_raw, "unhealthy");
    int code_schema = std::getenv("SCHEMA_VERSION") ? std::atoi(std::getenv("SCHEMA_VERSION")) : json_get_int(meta_raw, "schema_version", 1);
    if (code_schema <= 0) code_schema = 1;
    std::string mode = %q;

    std::uint16_t port = static_cast<std::uint16_t>(std::getenv("PORT") ? std::atoi(std::getenv("PORT")) : 8080);
    std::filesystem::path data_dir = std::getenv("DATA_DIR") ? std::getenv("DATA_DIR") : "data";
    std::filesystem::create_directories(data_dir);
    auto schema_file = data_dir / "schema_version.txt";
    auto items_file = data_dir / "items.tsv";

    int disk_schema = 1;
    if (std::filesystem::exists(schema_file)) {
        try { disk_schema = std::stoi(read_file_str(schema_file)); } catch (...) { disk_schema = 1; }
    }
    if (code_schema > disk_schema) {
        disk_schema = code_schema;
        std::ofstream out(schema_file, std::ios::trunc);
        out << disk_schema << "\n";
    }

    // Optional UDP pulse listener
    int udp_fd = -1;
    std::thread udp_thread;
    if (const char* udp_env = std::getenv("UDP_PORT"); udp_env && std::atoi(udp_env) > 0) {
        int uport = std::atoi(udp_env);
        udp_fd = ::socket(AF_INET, SOCK_DGRAM, 0);
        if (udp_fd >= 0) {
            sockaddr_in addr{};
            addr.sin_family = AF_INET;
            addr.sin_port = htons(static_cast<uint16_t>(uport));
            ::inet_pton(AF_INET, "127.0.0.1", &addr.sin_addr);
            if (::bind(udp_fd, reinterpret_cast<sockaddr*>(&addr), sizeof(addr)) == 0) {
                udp_thread = std::thread([udp_fd, release]() {
                    char buf[2048];
                    while (!g_stop.load()) {
                        sockaddr_in peer{};
                        socklen_t plen = sizeof(peer);
                        ssize_t n = ::recvfrom(udp_fd, buf, sizeof(buf), 0, reinterpret_cast<sockaddr*>(&peer), &plen);
                        if (n <= 0) break;
                        std::string reply = "{\"ok\":true,\"framework\":\"rawcpp\",\"release\":\"" + json_escape(release) + "\"}";
                        ::sendto(udp_fd, reply.data(), reply.size(), 0, reinterpret_cast<sockaddr*>(&peer), plen);
                    }
                });
            }
        }
    }

    // Exercise LP64-safe integral constructors on raw::sdspa::SdspaValue and raw::live::StateValue
    raw::sdspa::SdspaValue lp64_sdspa_val(std::size_t{1});
    raw::live::StateValue lp64_live_val(std::size_t{1});
    (void)lp64_sdspa_val;
    (void)lp64_live_val;

#if defined(RAWX_USE_PREBUILT_MVC)
    raw::mvc::Application mvc_app;
    mvc_app.get("/", [release](raw::mvc::Context& ctx) {
        return ctx.render_string(
            "<!doctype html><html><body data-framework=\"rawcpp\"><h1>RawCPP ({{ release }})</h1></body></html>",
            {{"release", release}}
        );
    }, "home");
#else
    raw::view::Engine view_engine;
#endif

    std::mutex items_mu;
    raw::http::ServerConfig scfg;
    scfg.host = (std::getenv("HOST") && std::strlen(std::getenv("HOST")) > 0) ? std::getenv("HOST") : "127.0.0.1";
    scfg.port = port;
    scfg.worker_threads = 4;
    raw::http::Server server(scfg);

    server.set_handler([&](const raw::http::Request& req) -> raw::http::Response {
        raw::http::Response resp;
        if (req.path == "/") {
#if defined(RAWX_USE_PREBUILT_MVC)
            return mvc_app.handle_request(req);
#else
            resp.status = 200;
            resp.headers["Content-Type"] = "text/html; charset=utf-8";
            resp.body = view_engine.render_string(
                "<!doctype html><html><body data-framework=\"rawcpp\"><h1>RawCPP ({{ release }})</h1></body></html>",
                {{"release", release}}
            );
            return resp;
#endif
        }
        if (req.path == "/healthz") {
            bool fail_env = std::getenv("FAIL_HEALTH") && std::string(std::getenv("FAIL_HEALTH")) == "true";
            int cur_disk = 1;
            if (std::filesystem::exists(schema_file)) {
                try { cur_disk = std::stoi(read_file_str(schema_file)); } catch (...) { cur_disk = 1; }
            }
            resp.headers["Content-Type"] = "application/json; charset=utf-8";
            if (fail_env || unhealthy_meta || cur_disk > code_schema) {
                resp.status = 503;
                resp.body = "{\"ok\":false,\"framework\":\"rawcpp\",\"release\":\"" + json_escape(release) + "\"}";
                return resp;
            }
            resp.status = 200;
            resp.body = "{\"ok\":true,\"framework\":\"rawcpp\",\"mode\":\"" + json_escape(mode) +
                        "\",\"release\":\"" + json_escape(release) +
                        "\",\"schema_version\":" + std::to_string(code_schema) + "}";
            return resp;
        }
        if (req.path == "/version") {
            bool has_sec = std::getenv("APP_SECRET") && std::strlen(std::getenv("APP_SECRET")) > 0;
            resp.status = 200;
            resp.headers["Content-Type"] = "application/json; charset=utf-8";
            resp.body = "{\"framework\":\"rawcpp\",\"composition_mode\":\"" + json_escape(mode) +
                        "\",\"release\":\"" + json_escape(release) +
                        "\",\"schema_version\":" + std::to_string(code_schema) +
                        ",\"secret_configured\":" + (has_sec ? "true" : "false") + "}";
            return resp;
        }
        if (req.path == "/items" && req.method == "GET") {
            std::lock_guard<std::mutex> lk(items_mu);
            std::istringstream iss(read_file_str(items_file));
            std::string line;
            std::vector<std::string> rows;
            while (std::getline(iss, line)) {
                auto t1 = line.find('\t');
                auto t2 = line.find('\t', t1 == std::string::npos ? 0 : t1 + 1);
                if (t1 != std::string::npos && t2 != std::string::npos) {
                    rows.push_back("{\"key\":\"" + json_escape(line.substr(0, t1)) +
                                   "\",\"value\":\"" + json_escape(line.substr(t1 + 1, t2 - t1 - 1)) +
                                   "\",\"release\":\"" + json_escape(line.substr(t2 + 1)) + "\"}");
                }
            }
            std::string joined;
            for (size_t i = 0; i < rows.size(); ++i) {
                if (i > 0) joined += ",";
                joined += rows[i];
            }
            resp.status = 200;
            resp.headers["Content-Type"] = "application/json; charset=utf-8";
            resp.body = "{\"ok\":true,\"framework\":\"rawcpp\",\"count\":" + std::to_string(rows.size()) + ",\"items\":[" + joined + "]}";
            return resp;
        }
        if (req.path == "/items" && req.method == "POST") {
            std::string k = json_get_str(req.body, "key");
            std::string v = json_get_str(req.body, "value");
            std::lock_guard<std::mutex> lk(items_mu);
            {
                std::ofstream out(items_file, std::ios::app);
                out << k << "\t" << v << "\t" << release << "\n";
            }
            std::istringstream iss(read_file_str(items_file));
            size_t cnt = 0;
            std::string l;
            while (std::getline(iss, l)) if (!l.empty()) ++cnt;
            resp.status = 201;
            resp.headers["Content-Type"] = "application/json; charset=utf-8";
            resp.body = "{\"ok\":true,\"count\":" + std::to_string(cnt) + "}";
            return resp;
        }
        resp.status = 404;
        resp.body = "not found";
        return resp;
    });

    server.set_upgrade_handler([release](int client_fd, const raw::http::Request& req) {
        std::string sec_key = req.header("Sec-WebSocket-Key");
        if (sec_key.empty()) sec_key = req.header("sec-websocket-key");
        if (sec_key.empty()) {
            ::close(client_fd);
            return;
        }
        std::string hs = raw::ws::build_handshake_response(sec_key);
        (void)::send(client_fd, hs.data(), hs.size(), 0);
        std::vector<uint8_t> buf(4096);
        while (!g_stop.load()) {
            ssize_t n = ::recv(client_fd, buf.data(), buf.size(), 0);
            if (n <= 0) break;
            auto dec = raw::ws::decode_frame(std::span<const uint8_t>(buf.data(), static_cast<size_t>(n)));
            if (!dec) continue;
            if (dec->frame.opcode == raw::ws::Opcode::Close) {
                auto cf = raw::ws::encode_close(1000, "bye");
                (void)::send(client_fd, cf.data(), cf.size(), 0);
                break;
            }
            std::string txt = dec->frame.text();
            std::string id = json_get_str(txt, "id");
            std::string route = json_get_str(txt, "route");
            if (route.empty()) route = json_get_str(txt, "event");
            std::string reply;
            if (!id.empty() && !route.empty()) {
                reply = "{\"v\":1,\"kind\":\"response\",\"id\":\"" + json_escape(id) + "\",\"route\":\"" + json_escape(route) +
                        "\",\"status\":200,\"payload\":{\"ok\":true,\"framework\":\"rawcpp\",\"release\":\"" + json_escape(release) + "\"}}";
            } else {
                reply = "{\"ok\":true,\"framework\":\"rawcpp\",\"echo\":\"" + json_escape(txt) + "\"}";
            }
            auto out = raw::ws::encode_text(reply, false);
            if (::send(client_fd, out.data(), out.size(), 0) <= 0) break;
        }
        ::close(client_fd);
    });

    if (!server.bind()) {
        return 2;
    }
    server.start_background();
    while (!g_stop.load()) {
        std::this_thread::sleep_for(std::chrono::milliseconds(50));
    }
    server.stop();
    if (udp_fd >= 0) {
        ::shutdown(udp_fd, SHUT_RDWR);
        ::close(udp_fd);
    }
    if (udp_thread.joinable()) udp_thread.join();
    return 0;
}
`, mode)

	if err := os.WriteFile(filepath.Join(repoDir, "CMakeLists.txt"), []byte(cmakeTxt), 0o640); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(repoDir, "build_rawcpp.sh"), []byte(buildSh), 0o750); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(repoDir, "assets", "app.css"), []byte("body{margin:0}\n"), 0o640); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(repoDir, "src", "main.cpp"), []byte(mainCpp), 0o640)
}
