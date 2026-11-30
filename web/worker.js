// Runs the Go/WebAssembly engine off the main thread so the page stays responsive.
const version = new URL(self.location.href).searchParams.get('v') || '';
const q = version ? `?v=${encodeURIComponent(version)}` : '';
importScripts('wasm_exec.js' + q);

let ready = false;
self.fileakedReady = () => { ready = true; postMessage({ type: 'ready' }); };

async function loadWasm() {
  if (typeof DecompressionStream === 'function') {
    try {
      const r = await fetch('fileaked.wasm.gz' + q);
      if (r.ok && r.body) {
        return await new Response(r.body.pipeThrough(new DecompressionStream('gzip'))).arrayBuffer();
      }
    } catch (_) { /* fall back to the uncompressed file */ }
  }
  const r = await fetch('fileaked.wasm' + q);
  if (!r.ok) throw new Error(`could not download the engine (HTTP ${r.status})`);
  return r.arrayBuffer();
}

(async () => {
  try {
    const go = new Go();
    const { instance } = await WebAssembly.instantiate(await loadWasm(), go.importObject);
    go.run(instance).then(() => {
      if (ready) postMessage({ type: 'fatal', error: 'the engine stopped unexpectedly' });
    });
  } catch (e) {
    postMessage({ type: 'fatal', error: String((e && e.message) || e) });
  }
})();

self.onmessage = (ev) => {
  const { id, op, args } = ev.data;
  let result;
  try {
    if (!ready || typeof self.FiLeaked?.[op] !== 'function') throw new Error('engine not ready');
    result = self.FiLeaked[op](...args);
  } catch (e) {
    result = { ok: false, code: 'internal', error: String((e && e.message) || e) };
  }
  const transfer = [];
  if (result.files) for (const f of result.files) transfer.push(f.data.buffer);
  if (result.zip) transfer.push(result.zip.buffer);
  postMessage({ type: 'result', id, result }, transfer);
};
