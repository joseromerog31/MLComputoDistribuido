"use strict";

const HISTORY_KEY = "liga-mx-ml-jobs-v2";
const POLL_MS = 1500;
const MAX_POLL_MS = 6 * 60 * 1000;
const JOB_ID = /^job-[0-9a-f]{32}$/;
const TERMINAL = new Set(["completed", "failed"]);
const VALID_STATUS = new Set(["queued", "processing", "completed", "failed"]);
const $ = id => document.getElementById(id);
const number = value => value == null ? "—" : Number(value).toLocaleString("es-MX");
const duration = ms => ms == null ? "—" : ms < 1000 ? `${Math.round(ms)} ms` : `${(ms / 1000).toFixed(2)} s`;
const statusLabel = status => ({queued:"En cola", processing:"Procesando", completed:"Completado", failed:"Fallido"})[status] || "Sin trabajo";
let history = readHistory();
let busy = false;
let pollController = null;

function node(tag, className, value) {
  const el = document.createElement(tag);
  if (className) el.className = className;
  if (value !== undefined) el.textContent = String(value);
  return el;
}
function readHistory() {
  try {
    const saved = JSON.parse(localStorage.getItem(HISTORY_KEY) || "[]");
    return Array.isArray(saved) ? saved.filter(x => x && JOB_ID.test(x.id)).slice(0, 20) : [];
  } catch { return []; }
}
function saveHistory() {
  try { localStorage.setItem(HISTORY_KEY, JSON.stringify(history)); }
  catch { /* El seguimiento sigue funcionando sin almacenamiento local. */ }
}
function remember(id, values) {
  const old = history.find(x => x.id === id) || {id, mode:null, requested:null, processed:null, workers:null, submittedAt:null, elapsed:null};
  const entry = {...old, ...values, id};
  history = [entry, ...history.filter(x => x.id !== id)].slice(0, 20);
  saveHistory();
  renderHistory();
  return entry;
}
function notice(id, text, type = "subtle") {
  const el = $(id);
  el.className = `notice ${type}`;
  el.textContent = text;
}
function setBusy(value) {
  busy = value;
  $("run-button").disabled = value;
  $("run-label").textContent = value ? "Trabajo en curso…" : "▶ Ejecutar lote";
  for (const button of document.querySelectorAll("[data-job]")) button.disabled = value;
}

// Devuelve texto para /health y JSON para los endpoints de trabajos.
async function request(url, options = {}, timeoutMs = 15000, externalSignal) {
  const controller = new AbortController();
  const cancel = () => controller.abort();
  if (externalSignal?.aborted) cancel();
  externalSignal?.addEventListener("abort", cancel, {once:true});
  const timer = setTimeout(cancel, timeoutMs);
  try {
    const response = await fetch(url, {...options, signal:controller.signal, cache:"no-store"});
    const raw = await response.text();
    let data = raw;
    try { data = JSON.parse(raw); } catch { /* /health devuelve texto plano. */ }
    const location = response.headers.get("Location");
    if (!response.ok) {
      const error = new Error(`HTTP ${response.status}: ${typeof data === "string" ? data.trim() : (data?.error || response.statusText)}`);
      error.status = response.status;
      error.location = location;
      throw error;
    }
    return {data, status:response.status, location};
  } finally {
    clearTimeout(timer);
    externalSignal?.removeEventListener("abort", cancel);
  }
}
function jobFromLocation(location) {
  const id = typeof location === "string" && location.startsWith("/jobs/") ? location.slice(6) : "";
  return JOB_ID.test(id) ? id : null;
}
async function checkHealth() {
  const start = performance.now();
  try {
    const result = await request("/health", {}, 8000);
    const healthy = typeof result.data === "string" && result.data.trim() === "ok";
    $("top-health").className = `status-chip ${healthy ? "good" : "bad"}`;
    $("top-health").textContent = healthy ? "API conectada" : "Respuesta inesperada";
    $("stat-health").textContent = healthy ? "En línea" : "Revisar";
    $("stat-health-details").textContent = `GET /health · ${duration(performance.now() - start)}`;
  } catch {
    $("top-health").className = "status-chip bad";
    $("top-health").textContent = "Sin conexión";
    $("stat-health").textContent = "Sin conexión";
    $("stat-health-details").textContent = "Comprueba ml-api y el port-forward";
  }
}
function validateJob(job, id) {
  if (!job || typeof job !== "object" || job.job_id !== id || !VALID_STATUS.has(job.status)) throw new Error("Respuesta de trabajo inválida.");
  if (job.status === "completed" && (!Array.isArray(job.predictions) || !Array.isArray(job.distribution))) throw new Error("El trabajo completado no contiene predicciones o distribución válidas.");
  return job;
}
function showJob(job) {
  const id = job.job_id;
  const previous = history.find(x => x.id === id);
  const changes = {status:job.status};
  if (TERMINAL.has(job.status)) {
    changes.processed = job.total_records ?? null;
    changes.workers = job.workers_used ?? null;
    if (previous?.submittedAt != null && previous.elapsed == null) changes.elapsed = Math.max(0, Date.now() - previous.submittedAt);
  }
  const entry = remember(id, changes);
  $("current-id").textContent = id;
  $("current-status").className = `ml-state ${job.status}`;
  $("current-status").textContent = statusLabel(job.status);
  let message = `${statusLabel(job.status)} · ${id}`;
  if (job.status === "completed") {
    message += ` · ${number(job.total_records)} registros, ${number(job.workers_used)} workers.`;
    renderResults(job, entry.elapsed);
  } else if (job.status === "failed") message += ` · ${job.error || "El backend reportó un error."}`;
  else message += " · Consultando estado en PostgreSQL mediante la API.";
  $("current-detail").textContent = message;
  const type = job.status === "failed" ? "error" : job.status === "completed" ? "success" : "subtle";
  notice("run-message", message, type);
}
function delay(ms, signal) {
  return new Promise((resolve, reject) => {
    if (signal.aborted) { reject(new Error("Seguimiento detenido")); return; }
    const timer = setTimeout(() => { signal.removeEventListener("abort", cancel); resolve(); }, ms);
    function cancel() { clearTimeout(timer); reject(new Error("Seguimiento detenido")); }
    signal.addEventListener("abort", cancel, {once:true});
  });
}
async function followJob(id) {
  pollController = new AbortController();
  const signal = pollController.signal;
  $("stop-polling").disabled = false;
  const deadline = Date.now() + MAX_POLL_MS;
  let failures = 0;
  try {
    while (!signal.aborted && Date.now() < deadline) {
      let result;
      try { result = await request(`/jobs/${encodeURIComponent(id)}`, {}, 10000, signal); }
      catch (error) {
        if (signal.aborted) throw error;
        if (error.status === 404 || error.status === 400 || (error.status && error.status < 500 && error.status !== 429)) throw error;
        failures++;
        if (failures >= 3) throw new Error(`No se pudo consultar el estado: ${error.message}`);
        notice("run-message", `Error temporal de consulta. Reintentando (${failures}/3)…`);
        await delay(POLL_MS * failures, signal);
        continue;
      }
      failures = 0;
      if (signal.aborted) break;
      const job = validateJob(result.data, id);
      showJob(job);
      if (TERMINAL.has(job.status)) return;
      await delay(POLL_MS, signal);
    }
    if (!signal.aborted) throw new Error("Se agotó el tiempo de seguimiento. Puedes consultarlo desde Actividad reciente.");
  } catch (error) {
    if (!signal.aborted) throw error;
  } finally {
    if (signal.aborted) {
      const message = "Seguimiento detenido en el navegador. El trabajo NO se canceló en el servidor.";
      notice("run-message", message);
    }
    pollController = null;
    $("stop-polling").disabled = true;
  }
}
async function runBatch(event) {
  event.preventDefault();
  if (busy) return;
  const limit = Number($("batch-limit").value);
  if (!Number.isInteger(limit) || limit < 1 || limit > 5000) { notice("run-message", "El límite debe ser un entero entre 1 y 5,000.", "error"); return; }
  const mode = $("batch-mode").value === "sync" ? "sync" : "async";
  const endpoint = mode === "sync" ? "/predict-batch" : "/predict-batch-async";
  const submittedAt = Date.now();
  setBusy(true);
  notice("run-message", `Enviando POST ${endpoint} con ${number(limit)} registros…`);
  let id = null;
  try {
    let result;
    try {
      result = await request(endpoint, {method:"POST", headers:{"Content-Type":"application/json"}, body:JSON.stringify({limit})}, mode === "sync" ? 125000 : 30000);
    } catch (error) {
      // La ruta síncrona puede devolver 502 con Location si el trabajo falló.
      id = jobFromLocation(error.location);
      if (!id) throw error;
      remember(id, {mode, requested:limit, submittedAt, status:"processing"});
      await followJob(id);
      return;
    }
    id = JOB_ID.test(result.data?.job_id || "") ? result.data.job_id : jobFromLocation(result.location);
    if (!id) throw new Error("La API no devolvió un job_id válido.");
    remember(id, {mode, requested:limit, submittedAt, status:result.data?.status || "queued"});
    if (result.data?.job_id === id && VALID_STATUS.has(result.data.status)) showJob(validateJob(result.data, id));
    if (!TERMINAL.has(result.data?.status)) await followJob(id);
  } catch (error) {
    const message = id ? `No se pudo seguir el trabajo ${id}: ${error.message}. Puedes consultarlo desde Actividad reciente.` : `No se confirmó el envío: ${error.message}. No se reenvió automáticamente; el servidor podría haber recibido la solicitud.`;
    notice("run-message", message, "error");
  } finally { setBusy(false); }
}
async function lookup(id) {
  if (busy) return;
  id = id.trim();
  if (!JOB_ID.test(id)) { notice("run-message", "Introduce un job_id válido (job- seguido de 32 caracteres hexadecimales).", "error"); return; }
  setBusy(true);
  notice("run-message", `Consultando ${id}…`);
  try { await followJob(id); }
  catch (error) { notice("run-message", `No se pudo consultar ${id}: ${error.message}`, "error"); }
  finally { setBusy(false); }
}
function renderDistribution(target, job) {
  target.replaceChildren();
  const rows = job.distribution;
  const total = rows.reduce((sum, row) => sum + Number(row.processed || 0), 0);
  if (!rows.length) { target.appendChild(node("p", "body-copy", "No hay distribución reportada.")); return; }
  for (const row of rows) {
    const item = node("div", "dist-row");
    const meta = node("div", "dist-meta");
    meta.append(node("span", "", row.worker), node("b", "", `${number(row.processed)} registros`));
    const track = node("div", "dist-bar-track");
    const fill = node("div", "dist-bar-fill");
    fill.style.width = `${total ? Math.max(0, Math.min(100, Number(row.processed) / total * 100)) : 0}%`;
    track.append(fill); item.append(meta, track); target.append(item);
  }
  target.append(node("div", "dist-summary", `${number(total)} registros distribuidos · ${number(job.workers_used)} workers`));
}
function renderResults(job, elapsed) {
  $("stat-workers").textContent = number(job.workers_used);
  $("stat-records").textContent = number(job.total_records);
  $("stat-latency").textContent = duration(elapsed);
  $("distribution-tag").textContent = "Datos reales";
  renderDistribution($("distribution-chart"), job);
}
function renderHistory() {
  const activity = $("activity-list");
  activity.replaceChildren();
  if (!history.length) {
    activity.append(node("div", "empty-inline", "No hay actividad registrada todavía."));
    return;
  }
  for (const entry of history.slice(0, 4)) {
    const row = node("div", "activity-row"), detail = node("div", "activity-content");
    detail.append(node("strong", "ml-break", entry.id), node("span", "", `${number(entry.requested)} solicitados · ${duration(entry.elapsed)}`));
    const button = node("button", "button small secondary ml-history-button", "Consultar");
    button.type = "button";
    button.dataset.job = entry.id;
    button.disabled = busy;
    button.addEventListener("click", () => lookup(entry.id));
    row.append(node("span", "activity-method", entry.mode ? "POST" : "GET"), detail, node("span", "activity-status", statusLabel(entry.status)), button);
    activity.append(row);
  }
}
for (const button of document.querySelectorAll("[data-limit]")) button.addEventListener("click", () => { $("batch-limit").value = button.dataset.limit; updatePresets(); });
function updatePresets() { for (const button of document.querySelectorAll("[data-limit]")) button.classList.toggle("active", button.dataset.limit === $("batch-limit").value); }
$("batch-limit").addEventListener("input", updatePresets);
$("batch-form").addEventListener("submit", runBatch);
$("stop-polling").addEventListener("click", () => pollController?.abort());
$("refresh-health").addEventListener("click", checkHealth);
function updateClock() { $("header-time").textContent = new Date().toLocaleTimeString("es-MX", {hour:"2-digit", minute:"2-digit"}); }
updateClock(); setInterval(updateClock, 60000);
renderHistory(); checkHealth(); setInterval(checkHealth, 15000);