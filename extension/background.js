// Breebly - Background Service Worker
// Cross-browser WebExtension API wrapper
// Both browsers expose the callback-compatible chrome namespace.
const api = typeof chrome !== 'undefined' ? chrome : browser;

const HOST_NAME = 'com.breebly.host';

// State
let nativePort = null;
let detectedStreams = {}; // tabId -> Array of { url, mime, referer, origin, timestamp }
let streamRevision = 0; // Lets an open popup discover new sources without polling on every progress tick.
let activeJobs = {};      // jobId -> job details + progress
let queuedJobs = [];      // Array of job specs
let history = [];         // Max 50 finished jobs
let bootstrapStatus = null; // { component, status, percent, message }
let hostConnected = false;
let hostEngine = null;
const hostWaiters = new Set(); // callbacks waiting for hello, disconnect, or timeout

// Cookie files live only in this worker. The durable queue records whether a file must be reselected.
const manualCookies = new Map();
let maxConcurrent = 1;
let snapshotReady = false;
let loadingState = true;
const afterLoad = [];
const queueWrites = [];
let pendingWaitingEdits = 0;
api.storage.local.get(['history', 'downloadQueue', 'maxConcurrent'], (res) => {
  history = Array.isArray(res.history) ? res.history : [];
  const saved = res.downloadQueue || {};
  queuedJobs = Array.isArray(saved.waiting) ? saved.waiting : [];
  for (const job of saved.dispatched || []) activeJobs[job.job_id] = job;
  maxConcurrent = concurrencyLimit(res.maxConcurrent);
  loadingState = false;
  if (nativePort) configureHost(nativePort);
  for (const resume of afterLoad.splice(0)) resume();
});

function concurrencyLimit(value) {
  return Number.isInteger(value) ? Math.max(1, Math.min(3, value)) : 1;
}

function configureHost(port) {
  port.postMessage({ protocol_version: 1, request_id: generateUUID(), action: 'set_concurrency', limit: maxConcurrent });
  requestJobList(port);
}

// Persist only job inputs, never cookie text, transient browser data, or progress updates.
function queueRecord(job) {
  const record = {};
  for (const key of ['job_id', 'url', 'page_url', 'source_type', 'stream_url', 'title', 'format', 'quality', 'output_dir', 'playlist',
    'playlist_items', 'playlist_subfolder', 'pass_cookies', 'pass_headers', 'referer', 'origin', 'custom_flags', 'needs_cookie_file']) {
    if (job[key] !== undefined) record[key] = job[key];
  }
  return record;
}

// Build each snapshot when its turn starts, after earlier writes have settled.
// Waiting edits are pure: on success apply the edit to the current list (host
// reconciliation may have removed an entry while storage was pending).
function saveQueue(done = () => {}, editWaiting) {
  if (editWaiting) pendingWaitingEdits++;
  queueWrites.push(() => {
    const waiting = editWaiting ? editWaiting(queuedJobs) : queuedJobs;
    const data = {
      downloadQueue: { waiting: waiting.map(queueRecord), dispatched: Object.values(activeJobs).map(queueRecord) },
      history: history.slice()
    };
    api.storage.local.set(data, () => {
      const error = api.runtime.lastError?.message;
      if (editWaiting) {
        if (!error) queuedJobs = editWaiting(queuedJobs);
        pendingWaitingEdits--;
      }
      try { done(error); } finally {
        queueWrites.shift();
        if (queueWrites.length) queueWrites[0]();
      }
    });
  });
  if (queueWrites.length === 1) queueWrites[0]();
}

function requestJobList(port) {
  port.postMessage({
    protocol_version: 1,
    request_id: generateUUID(),
    action: 'list_jobs',
    include_history: true,
    history_limit: 50
  });
}

// 1. Native Messaging Lifecycle
function getNativePort() {
  if (nativePort) return nativePort;

  try {
    const port = api.runtime.connectNative(HOST_NAME);
    nativePort = port;
    // "Connected" means the companion answered hello, not merely that connectNative returned.
    hostConnected = false;

    snapshotReady = false;
    port.onMessage.addListener((msg) => { if (nativePort === port) handleNativeMessage(msg); });

    port.onDisconnect.addListener(() => {
      const err = api.runtime.lastError ? api.runtime.lastError.message : 'Disconnected';
      console.warn('Native host disconnected:', err);
      if (nativePort !== port) return; // an older port closing after a reconnect must not affect the new one
      nativePort = null;
      hostConnected = false;
      snapshotReady = false;
      failJobsAfterDisconnect();
      settleHostWaiters();
      broadcastToPopup({ type: 'HOST_STATUS', connected: false });
      syncState();
    });

    // Send initial handshake
    sendNativeMessage({
      protocol_version: 1,
      request_id: generateUUID(),
      action: 'hello',
      extension: {
        name: 'Breebly',
        version: api.runtime.getManifest().version,
        browser: typeof browser !== 'undefined' ? 'firefox' : 'chrome'
      }
    });

    // Request standard user directories (Downloads, Videos, Desktop)
    sendNativeMessage({
      protocol_version: 1,
      request_id: generateUUID(),
      action: 'get_default_dirs'
    });

    if (!loadingState) configureHost(port);
  } catch (e) {
    console.error('Failed to connect to native messaging host:', e);
    nativePort = null;
    hostConnected = false;
  }

  return nativePort;
}

function sendNativeMessage(msg) {
  const port = getNativePort();
  if (port) {
    try { port.postMessage(msg); return true; } catch (_) { return false; }
  }
  return false;
}

// Resolves every pending waitForHost() with the current connection state.
function settleHostWaiters() {
  for (const finish of hostWaiters) finish();
}

// Resolves with whether the companion is connected, waiting up to `ms` for it to answer hello.
function waitForHost(ms) {
  if (hostConnected) return Promise.resolve(true);
  return new Promise((resolve) => {
    function finish() {
      clearTimeout(timer);
      hostWaiters.delete(finish);
      resolve(hostConnected);
    }
    const timer = setTimeout(finish, ms);
    hostWaiters.add(finish);
  });
}

// The companion process is gone: whatever it was downloading will never report back.
function failJobsAfterDisconnect() {
  for (const job of Object.values(activeJobs)) {
    interruptJob(job, 'The companion disconnected. Retry this download from History.');
    delete activeJobs[job.job_id];
  }
  if (!loadingState) saveQueue();
}

function interruptJob(job, reason) {
  addToHistory({ ...job, local_only: true, status: 'interrupted', error_code: 'INTERRUPTED', error_message: reason });
  manualCookies.delete(job.job_id);
}

// 2. Handle Events from Go Host
function handleNativeMessage(msg) {
  const event = msg.event;

  if (event === 'hello_result') {
    hostConnected = true;
    settleHostWaiters();
    checkQueue(); // jobs that waited while the companion was away can start now
    hostEngine = msg.engine;
    if (msg.default_download_dir) {
      api.storage.local.set({ defaultDownloadDir: msg.default_download_dir });
    }
    broadcastToPopup({
      type: 'HOST_STATUS',
      connected: true,
      engine: hostEngine,
      defaultDownloadDir: msg.default_download_dir
    });
    return;
  }

  if (event === 'get_default_dirs_result') {
    if (msg.directories) {
      api.storage.local.set({ standardDirs: msg.directories });
      broadcastToPopup({
        type: 'STANDARD_DIRS_RESULT',
        directories: msg.directories
      });
    }
    return;
  }

  if (event === 'pick_folder_result') {
    broadcastToPopup({
      type: 'PICK_FOLDER_RESULT',
      ok: msg.ok,
      path: msg.path,
      cancelled: msg.cancelled,
      error: msg.error
    });
    return;
  }

  if (event === 'list_jobs_result') {
    if (msg.history && Array.isArray(msg.history)) {
      // The companion owns job state; only the browser remembers how the user configured a retry.
      const known = new Map([...history, ...queuedJobs, ...Object.values(activeJobs)].map((job) => [job.job_id, job]));
      const records = new Map(msg.history.filter(Boolean).map((job) => [job.job_id, job]));
      const owned = new Set([...(msg.active_jobs || []), ...(msg.queued_jobs || [])]);
      if (!snapshotReady) {
        // A waiting record may already be known to the host; a dispatched record must never be replayed.
        queuedJobs = queuedJobs.filter((job) => {
          if (owned.has(job.job_id)) activeJobs[job.job_id] = job;
          if (records.has(job.job_id) || owned.has(job.job_id)) {
            manualCookies.delete(job.job_id);
            return false;
          }
          if (job.needs_cookie_file && !manualCookies.has(job.job_id)) {
            interruptJob(job, 'Select your cookie file again to retry this download.');
            return false;
          }
          return true;
        });
        for (const job of Object.values(activeJobs)) {
          if (owned.has(job.job_id)) {
            job.status = records.get(job.job_id)?.state || 'accepted';
            job.host_started = true;
          } else {
            if (!records.has(job.job_id)) interruptJob(job, 'Download interrupted before the companion recorded its outcome.');
            delete activeJobs[job.job_id];
          }
        }
      }
      const localOnly = history.filter((job) => job.local_only && !records.has(job.job_id));
      const hostHistory = [...records.values()].filter((job) => !activeJobs[job.job_id]).map((j) => {
        const saved = known.get(j.job_id) || {};
        return {
          pass_headers: saved.pass_headers === true,
          needs_cookie_file: !!saved.needs_cookie_file,
          page_url: saved.page_url,
          source_type: saved.source_type,
          referer: saved.referer,
          origin: saved.origin,
          playlist: saved.playlist,
          playlist_items: saved.playlist_items,
          playlist_subfolder: saved.playlist_subfolder,
          custom_flags: saved.custom_flags,
          ...j,
          status: j.status || j.state || 'completed',
          format: j.format || 'mp4',
          quality: j.quality || '',
          pass_cookies: !!(j.pass_cookies ?? saved.pass_cookies)
        };
      });
      history = [...localOnly, ...hostHistory].slice(0, 50);
      snapshotReady = true;
      saveQueue();
      checkQueue();
    }
    syncState();
    return;
  }

  if (event === 'bootstrap' || event === 'bootstrap_progress') {
    bootstrapStatus = {
      component: msg.component,
      status: msg.status,
      percent: msg.percent || 0,
      message: msg.message || ''
    };
    if (msg.status === 'ready' || msg.status === 'failed') {
      const finished = bootstrapStatus;
      setTimeout(() => {
        if (bootstrapStatus === finished) {
          bootstrapStatus = null;
          broadcastToPopup({ type: 'BOOTSTRAP_UPDATE', status: null });
        }
      }, msg.status === 'ready' ? 3000 : 15000);
    }
    broadcastToPopup({ type: 'BOOTSTRAP_UPDATE', status: bootstrapStatus });
    return;
  }

  if (event === 'job_accepted') {
    const job = activeJobs[msg.job_id];
    if (job) {
      job.status = 'accepted';
    }
    syncState();
    return;
  }

  if (event === 'job_update' || event === 'progress') {
    const job = activeJobs[msg.job_id];
    if (job) {
      job.status = msg.status || 'downloading';
      job.percent = msg.percent || 0;
      job.speed = msg.speed || '';
      job.eta = msg.eta || '';
      if (msg.item_index) job.item_index = msg.item_index;
      if (msg.item_total) job.item_total = msg.item_total;
    }
    broadcastToPopup({ type: 'JOB_PROGRESS', job_id: msg.job_id, data: msg, streamRevision });
    return;
  }

  if (event === 'job_complete' || event === 'complete') {
    const job = activeJobs[msg.job_id];
    if (job) {
      job.status = 'completed';
      job.filename = msg.filename || 'Downloaded Media';
      job.output_dir = msg.output_dir || job.output_dir;
      job.completed_at = msg.completed_at || new Date().toISOString();

      addToHistory(job);
      delete activeJobs[msg.job_id];
      saveQueue();
    }
    syncState();
    checkQueue();
    broadcastToPopup({ type: 'JOB_COMPLETED', job_id: msg.job_id, data: msg });
    return;
  }

  if (event === 'job_error' || event === 'error') {
    const job = activeJobs[msg.job_id];
    if (job) {
      job.status = msg.code === 'CANCELLED' ? 'cancelled' : 'failed';
      job.error_message = msg.message || 'Download failed';
      job.error_code = msg.code || '';
      // A host-side storage failure can precede creation of any durable host row.
      job.local_only = msg.code === 'INTERNAL_ERROR';
      job.completed_at = new Date().toISOString();

      addToHistory(job);
      delete activeJobs[msg.job_id];
      saveQueue();
    }
    syncState();
    checkQueue();
    broadcastToPopup({ type: 'JOB_ERROR', job_id: msg.job_id, data: msg });
    return;
  }

  if (event === 'open_folder_result') {
    broadcastToPopup({ type: 'OPEN_FOLDER_RESULT', data: msg });
    return;
  }
}

function addToHistory(job) {
  history = history.filter((h) => h.job_id !== job.job_id);
  history.unshift({
    local_only: !!job.local_only,
    needs_cookie_file: !!job.needs_cookie_file,
    job_id: job.job_id,
    title: job.title || job.url || 'Media Download',
    url: job.url || '',
    page_url: job.page_url,
    source_type: job.source_type,
    format: job.format || 'mp4',
    quality: job.quality || 'best',
    status: job.status || job.state || 'completed',
    output_dir: job.output_dir || '',
    filename: job.filename || '',
    error_message: job.error_message || '',
    error_code: job.error_code || '',
    pass_cookies: !!job.pass_cookies,
    pass_headers: job.pass_headers !== false,
    referer: job.referer || null,
    origin: job.origin || null,
    playlist: !!job.playlist,
    playlist_items: job.playlist_items || null,
    playlist_subfolder: job.playlist_subfolder !== false,
    custom_flags: job.custom_flags || '',
    completed_at: job.completed_at || new Date().toISOString()
  });
  if (history.length > 50) {
    history = history.slice(0, 50);
  }
}

function syncState() {
  const activeCount = Object.keys(activeJobs).length;
  const queuedCount = queuedJobs.length;
  const total = activeCount + queuedCount;

  if (api.action && api.action.setBadgeText) {
    api.action.setBadgeText({ text: total > 0 ? String(total) : '' });
    api.action.setBadgeBackgroundColor({ color: '#2563EB' });
  }

  broadcastToPopup({
    type: 'STATE_SNAPSHOT',
    activeJobs: Object.values(activeJobs),
    queuedJobs,
    history,
    bootstrapStatus,
    hostConnected
  });
}

function checkQueue() {
  if (!hostConnected || !snapshotReady || pendingWaitingEdits) return;
  while (queuedJobs.length && Object.keys(activeJobs).length < maxConcurrent) {
    const job = queuedJobs.shift();
    activeJobs[job.job_id] = { ...job, status: 'starting', percent: 0 };
    const port = nativePort;
    saveQueue((error) => {
      if (!activeJobs[job.job_id] || nativePort !== port) return;
      if (error) {
        delete activeJobs[job.job_id];
        interruptJob(job, 'Could not save the queue: ' + error);
        saveQueue();
        syncState();
        checkQueue();
        return;
      }
      dispatchJob(job);
    });
  }
  syncState();
}

async function dispatchJob(jobSpec) {
  const pending = activeJobs[jobSpec.job_id];
  const port = nativePort;
  let cookieText = manualCookies.get(jobSpec.job_id);
  manualCookies.delete(jobSpec.job_id);

  // Convert cookies if requested (Mode A)
  if (jobSpec.pass_cookies && !cookieText) {
    try {
      const allCookies = [];
      for (const url of cookieLookupUrls(jobSpec.url, jobSpec.stream_url)) {
        try {
          const cookies = await api.cookies.getAll({ url });
          if (cookies) allCookies.push(...cookies);
        } catch (error) {
          console.warn('Cookie lookup failed:', error);
        }
      }

      // Deduplicate cookies by domain + path + name
      const uniqueCookies = [];
      const seen = new Set();
      for (const c of allCookies) {
        const key = `${c.domain}|${c.path}|${c.name}`;
        if (!seen.has(key)) {
          seen.add(key);
          uniqueCookies.push(c);
        }
      }

      cookieText = formatNetscapeCookies(uniqueCookies);
    } catch (e) {
      console.warn('Cookie retrieval failed:', e);
    }
  }

  // The user cancelled while cookies were being collected: nothing was sent to the companion yet, so just stop.
  if (!pending || activeJobs[jobSpec.job_id] !== pending || nativePort !== port) return;

  // Send start action to host
  const sent = sendNativeMessage({
    protocol_version: 1,
    request_id: generateUUID(),
    action: 'start',
    job_id: jobSpec.job_id,
    url: jobSpec.url,
    source_type: jobSpec.source_type,
    title: jobSpec.title,
    format: jobSpec.format,
    quality: jobSpec.quality,
    output_dir: jobSpec.output_dir,
    playlist: jobSpec.playlist,
    playlist_items: jobSpec.playlist_items || null,
    playlist_subfolder: jobSpec.playlist_subfolder,
    cookies: cookieText || null,
    // "Help sites recognise this download" off: send no browser identity or page headers.
    user_agent: jobSpec.pass_headers === false ? null : navigator.userAgent,
    referer: jobSpec.pass_headers === false ? null : (jobSpec.referer || null),
    origin: jobSpec.pass_headers === false ? null : (jobSpec.origin || null),
    custom_flags: jobSpec.custom_flags || null
  });

  if (sent && activeJobs[jobSpec.job_id]) activeJobs[jobSpec.job_id].host_started = true;

  if (!sent) {
    const job = activeJobs[jobSpec.job_id];
    if (job) {
      job.status = 'failed';
      job.local_only = true;
      job.error_code = 'HOST_DISCONNECTED';
      job.error_message = 'The Breebly companion stopped or is not running. Open it, then try again.';
      job.completed_at = new Date().toISOString();
      addToHistory(job);
      delete activeJobs[jobSpec.job_id];
      saveQueue();
      syncState();
      broadcastToPopup({ type: 'JOB_ERROR', job_id: jobSpec.job_id, data: { message: job.error_message } });
    }
  } else {
    syncState();
  }
}

// 3. Network Stream Sniffer (webRequest)
// Classifies a URL by its path (not by lookalike hosts or query strings) as a stream/media URL we can offer.
// Returns 'HLS' | 'DASH' | 'MP4' | 'WEBM' | 'STREAM', or null for anything else, including stream segments.
function classifyStreamUrl(rawUrl) {
  let path;
  try { path = new URL(rawUrl).pathname.toLowerCase(); } catch (_) { return null; }
  if (/\.(ts|m4s)$/.test(path) || /(^|\/)seg-[^/]*$/.test(path)) return null;
  if (path.endsWith('.m3u8')) return 'HLS';
  if (path.endsWith('.mpd')) return 'DASH';
  if (path.endsWith('.mp4')) return 'MP4';
  if (path.endsWith('.webm')) return 'WEBM';
  if (path.includes('/hls/') || path.includes('/dash/')) return 'STREAM';
  return null;
}

function rememberStream(details, type, headers = {}) {
  if (details.tabId < 0 || !type) return;
  const streams = detectedStreams[details.tabId] ||= [];
  const index = streams.findIndex((s) => s.url === details.url && s.frameId === details.frameId);
  if (index < 0) streamRevision++;
  const previous = index < 0 ? {} : streams.splice(index, 1)[0];
  streams.push({ ...previous, url: details.url, type, frameId: details.frameId, timestamp: Date.now(), ...headers });
  // HLS/DASH playlists are needed for the whole download. Segment requests must not evict them.
  if (streams.length > 20) {
    const expendable = streams.findIndex((s) => s.type !== 'HLS' && s.type !== 'DASH');
    streams.splice(expendable < 0 ? 0 : expendable, 1);
  }
}

// Keep only the page headers for in-flight player requests until the response identifies its type.
const pendingMediaHeaders = new Map();
if (api.webRequest && api.webRequest.onBeforeSendHeaders) {
  const onSendHeaders = (details) => {
    if (details.tabId < 0) return;
    const type = classifyStreamUrl(details.url);
    if (!type && !['xmlhttprequest', 'media'].includes(details.type)) return;
    const headers = {};
    for (const h of details.requestHeaders || []) {
      const name = h.name.toLowerCase();
      if (name === 'referer' || name === 'origin') headers[name] = h.value;
    }
    if (type) rememberStream(details, type, { referer: '', origin: '', ...headers });
    else if (Object.keys(headers).length) {
      pendingMediaHeaders.set(details.requestId, headers);
      if (pendingMediaHeaders.size > 256) pendingMediaHeaders.delete(pendingMediaHeaders.keys().next().value);
    }
  };
  try {
    api.webRequest.onBeforeSendHeaders.addListener(onSendHeaders, { urls: ['<all_urls>'] }, ['requestHeaders', 'extraHeaders']);
  } catch (_) {
    api.webRequest.onBeforeSendHeaders.addListener(onSendHeaders, { urls: ['<all_urls>'] }, ['requestHeaders']);
  }
}

// Some players fetch an opaque URL (no .m3u8/.mpd suffix). Recognise only actual manifest responses.
if (api.webRequest?.onHeadersReceived) {
  api.webRequest.onHeadersReceived.addListener((details) => {
    const headers = pendingMediaHeaders.get(details.requestId);
    pendingMediaHeaders.delete(details.requestId);
    if (details.tabId < 0 || details.statusCode < 200 || details.statusCode >= 300) return;
    const header = details.responseHeaders?.find((h) => h.name.toLowerCase() === 'content-type');
    const mime = header?.value?.split(';')[0].trim().toLowerCase();
    let type;
    if (mime === 'application/dash+xml') type = 'DASH';
    else if (['application/vnd.apple.mpegurl', 'application/x-mpegurl', 'audio/mpegurl', 'audio/x-mpegurl'].includes(mime)) type = 'HLS';
    if (type) rememberStream(details, type, headers);
  }, { urls: ['http://*/*', 'https://*/*'] }, ['responseHeaders']);
}

api.webRequest?.onErrorOccurred?.addListener((details) => pendingMediaHeaders.delete(details.requestId), { urls: ['<all_urls>'] });

// Clean up tab stream cache
if (api.tabs && api.tabs.onRemoved) {
  api.tabs.onRemoved.addListener((tabId) => {
    delete detectedStreams[tabId];
  });
}
if (api.tabs && api.tabs.onUpdated) {
  api.tabs.onUpdated.addListener((tabId, changeInfo) => {
    if (changeInfo.status === 'loading') {
      delete detectedStreams[tabId];
    }
  });
}

// 4. Popup Communication
api.runtime.onMessage.addListener((msg, sender, sendResponse) => {
  if (loadingState) afterLoad.push(() => handlePopupMessage(msg, sendResponse));
  else handlePopupMessage(msg, sendResponse);
  return true;
});

function handlePopupMessage(msg, sendResponse) {
  switch (msg.type) {
    case 'GET_STATE': {
      if (!nativePort) {
        getNativePort();
      }
      const tabId = msg.tabId;
      sendResponse({
        activeJobs: Object.values(activeJobs),
        queuedJobs,
        history,
        bootstrapStatus,
        hostConnected,
        streamRevision,
        detectedStreams: detectedStreams[tabId] || []
      });
      break;
    }
    case 'GET_STREAMS': {
      sendResponse(detectedStreams[msg.tabId] || []);
      break;
    }
    case 'REFRESH_HISTORY': {
      if (nativePort && snapshotReady) requestJobList(nativePort);
      sendResponse({ ok: true });
      break;
    }
    case 'RECONNECT_HOST': {
      if (nativePort && hostConnected) {
        configureHost(nativePort);
        sendResponse({ hostConnected: true });
        break;
      }
      if (nativePort && !hostConnected) {
        try { nativePort.disconnect(); } catch (_) {}
        nativePort = null;
        hostConnected = false;
      }
      getNativePort();
      // Answer once the companion has actually said hello (or has been seen to be missing), not before.
      waitForHost(3000).then((ok) => sendResponse({ hostConnected: ok }));
      break;
    }
    case 'ENQUEUE_JOB': {
      const job = queueRecord({ ...msg.job, job_id: generateUUID(), needs_cookie_file: !!msg.job.cookies });
      saveQueue((error) => {
        if (error) {
          sendResponse({ ok: false, error });
        } else {
          if (job.needs_cookie_file) manualCookies.set(job.job_id, msg.job.cookies);
          sendResponse({ ok: true, job_id: job.job_id });
          if (!nativePort) getNativePort();
        }
        checkQueue();
        syncState();
      }, (waiting) => [...waiting, job]);
      break;
    }
    case 'CANCEL_JOB': {
      const jobId = msg.job_id;
      if (queuedJobs.some((job) => job.job_id === jobId)) {
        saveQueue((error) => {
          if (!error) manualCookies.delete(jobId);
          sendResponse(error ? { ok: false, error } : { ok: true });
          checkQueue();
          syncState();
        }, (waiting) => waiting.filter((job) => job.job_id !== jobId));
        break;
      }
      if (activeJobs[jobId] && activeJobs[jobId].status === 'starting' && !activeJobs[jobId].host_started) {
        // Still gathering cookies: the companion has never heard of this job, so cancelling it there is meaningless.
        addToHistory({ ...activeJobs[jobId], status: 'cancelled', local_only: true });
        manualCookies.delete(jobId);
        delete activeJobs[jobId];
        saveQueue((error) => sendResponse(error ? { ok: false, error } : { ok: true }));
        checkQueue();
        break;
      } else {
        // Active job, send cancel to native host
        sendNativeMessage({
          protocol_version: 1,
          request_id: generateUUID(),
          action: 'cancel',
          job_id: jobId
        });
      }
      sendResponse({ ok: true });
      break;
    }
    case 'CLEAR_QUEUE': {
      saveQueue((error) => {
        // Enqueues after this clear have not committed; active jobs keep their files.
        if (!error) {
          for (const id of manualCookies.keys()) {
            if (!activeJobs[id]) manualCookies.delete(id);
          }
        }
        sendResponse(error ? { ok: false, error } : { ok: true });
        checkQueue();
        syncState();
      }, () => []);
      break;
    }
    case 'CLEAR_HISTORY': {
      history = [];
      saveQueue();
      sendNativeMessage({
        protocol_version: 1,
        request_id: generateUUID(),
        action: 'forget_history'
      });
      syncState();
      sendResponse({ ok: true });
      break;
    }
    case 'SET_CONCURRENCY': {
      maxConcurrent = concurrencyLimit(msg.limit);
      api.storage.local.set({ maxConcurrent });
      sendNativeMessage({ protocol_version: 1, request_id: generateUUID(), action: 'set_concurrency', limit: maxConcurrent });
      checkQueue();
      sendResponse({ ok: true });
      break;
    }
    case 'OPEN_FOLDER': {
      sendNativeMessage({
        protocol_version: 1,
        request_id: generateUUID(),
        action: 'open_folder',
        path: msg.path
      });
      sendResponse({ ok: true });
      break;
    }
    case 'PICK_FOLDER': {
      sendNativeMessage({
        protocol_version: 1,
        request_id: generateUUID(),
        action: 'pick_folder',
        title: msg.title || 'Select Download Folder',
        initial_path: msg.initialPath || ''
      });
      sendResponse({ ok: true });
      break;
    }
    case 'GET_STANDARD_DIRS': {
      sendNativeMessage({
        protocol_version: 1,
        request_id: generateUUID(),
        action: 'get_default_dirs'
      });
      sendResponse({ ok: true });
      break;
    }
  }
}

function broadcastToPopup(msg) {
  api.runtime.sendMessage(msg).catch(() => {
    // Popup may not be open, harmless
  });
}

// Let the browser apply domain, path and Secure rules. Never guess a parent domain for a tenant.
function cookieLookupUrls(pageUrl, streamUrl) {
  const urls = new Set();
  for (const value of [pageUrl, streamUrl]) {
    if (!value) continue;
    let url;
    try { url = new URL(value); } catch (_) { continue; }
    if (url.protocol !== 'http:' && url.protocol !== 'https:') continue;
    urls.add(url.href);
    // YouTube sign-in also uses the Google Accounts endpoint.
    const host = url.hostname.replace(/\.$/, '');
    if (value === pageUrl && url.protocol === 'https:' && (host === 'youtube.com' || host.endsWith('.youtube.com'))) {
      urls.add('https://accounts.google.com/');
    }
  }
  return [...urls];
}

function formatNetscapeCookies(cookies) {
  let lines = [
    '# Netscape HTTP Cookie File',
    '# https://curl.se/docs/http-cookies.html',
    '# This file was generated by Breebly.',
    ''
  ];
  for (const c of cookies) {
    if (!c.name || !c.domain) continue;

    let domain = c.domain;
    let flag = 'FALSE';
    if (domain.startsWith('.')) {
      flag = 'TRUE';
    } else if (!c.hostOnly) {
      domain = '.' + domain;
      flag = 'TRUE';
    }

    // A tab or line break inside a field would shift the columns or inject a second cookie line.
    const clean = (v) => String(v).replace(/[\t\r\n]/g, '');
    const path = clean(c.path || '/');
    const secure = c.secure ? 'TRUE' : 'FALSE';
    const expiration = c.expirationDate ? Math.round(c.expirationDate) : 0;
    const value = clean(c.value || '');

    lines.push(`${clean(domain)}\t${flag}\t${path}\t${secure}\t${expiration}\t${clean(c.name)}\t${value}`);
  }
  return lines.join('\n');
}

function generateUUID() {
  return 'xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx'.replace(/[xy]/g, (c) => {
    const r = Math.random() * 16 | 0;
    const v = c === 'x' ? r : (r & 0x3 | 0x8);
    return v.toString(16);
  });
}

// Connect immediately on startup
getNativePort();
