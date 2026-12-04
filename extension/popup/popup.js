// Breebly - Popup Script
const api = typeof chrome !== 'undefined' ? chrome : browser;

// DOM Elements
const tabBtns = document.querySelectorAll('.tab-btn');
const tabContents = document.querySelectorAll('.tab-content');
const hostStatusBadge = document.getElementById('hostStatusBadge');
const statusDot = document.getElementById('statusDot');
const statusText = document.getElementById('statusText');
const queueBadge = document.getElementById('queueBadge');

// Bootstrap Banner
const bootstrapBanner = document.getElementById('bootstrapBanner');
const bootstrapComponent = document.getElementById('bootstrapComponent');
const bootstrapMessage = document.getElementById('bootstrapMessage');
const bootstrapProgressFill = document.getElementById('bootstrapProgressFill');

// Download Tab Elements
const sourceSelect = document.getElementById('sourceSelect');
const sourceUrlPreview = document.getElementById('sourceUrlPreview');
const mediaTitle = document.getElementById('mediaTitle');
const sourceGroup = document.getElementById('sourceGroup');
const saveNote = document.getElementById('saveNote');
const checkAgainBtn = document.getElementById('checkAgainBtn');
const getCompanionLink = document.getElementById('getCompanionLink');

// Where people download the Breebly desktop companion (must be an https:// URL).
// The setup screen shows a "Get the companion" button only when this is set.
const COMPANION_DOWNLOAD_URL = 'https://github.com/bidhata/Breebly/releases/latest';
const formatMp4Radio = document.getElementById('formatMp4Radio');
const formatMp3Radio = document.getElementById('formatMp3Radio');
const videoQualityGroup = document.getElementById('videoQualityGroup');
const audioBitrateGroup = document.getElementById('audioBitrateGroup');
const qualitySelect = document.getElementById('qualitySelect');
const bitrateSelect = document.getElementById('bitrateSelect');
const playlistCheckbox = document.getElementById('playlistCheckbox');
const playlistSuboptions = document.getElementById('playlistSuboptions');
const playlistItemsInput = document.getElementById('playlistItemsInput');
const subfolderCheckbox = document.getElementById('subfolderCheckbox');
const downloadDirInput = document.getElementById('downloadDirInput');
const browseDirBtn = document.getElementById('browseDirBtn');
const dirHintText = document.getElementById('dirHintText');
const presetDownloadsBtn = document.getElementById('presetDownloadsBtn');
const presetVideosBtn = document.getElementById('presetVideosBtn');
const presetDesktopBtn = document.getElementById('presetDesktopBtn');
const passCookiesCheckbox = document.getElementById('passCookiesCheckbox');
const manualCookieFileInput = document.getElementById('manualCookieFileInput');
const manualCookieFileStatus = document.getElementById('manualCookieFileStatus');
const clearCookieFileBtn = document.getElementById('clearCookieFileBtn');
const passHeadersCheckbox = document.getElementById('passHeadersCheckbox');
const customFlagsInput = document.getElementById('customFlagsInput');
const clearFlagsBtn = document.getElementById('clearFlagsBtn');
const startDownloadBtn = document.getElementById('startDownloadBtn');

// Queue Tab Elements
const concurrencySelect = document.getElementById('concurrencySelect');
const clearQueueBtn = document.getElementById('clearQueueBtn');
const queueJobList = document.getElementById('queueJobList');
const emptyQueueMsg = document.getElementById('emptyQueueMsg');

// History Tab Elements
const clearHistoryBtn = document.getElementById('clearHistoryBtn');
const historyJobList = document.getElementById('historyJobList');
const emptyHistoryMsg = document.getElementById('emptyHistoryMsg');

const toast = document.getElementById('toast');

// State
let activeTabInfo = { url: '', title: '' };
let detectedStreamsList = [];
let currentTabId = null;
let streamRevision;
const activeProgress = new Map();
let pendingQueueRead = null;
let manualCookieContent = null;
let hostCheckedOnce = false;
let standardDirs = {
  downloads: '',
  videos: '',
  desktop: ''
};

// Initialize
document.addEventListener('DOMContentLoaded', async () => {
  setupTabs();
  setupFormatToggle();
  setupPlaylistToggle();
  setupStorageListeners();
  await loadActiveTab();
  api.runtime.onMessage.addListener(handleBackgroundMessage);
  loadState();

  if (hostStatusBadge) {
    hostStatusBadge.style.cursor = 'pointer';
    hostStatusBadge.title = 'Click to reconnect';
    hostStatusBadge.addEventListener('click', reconnectHost);
  }
  if (checkAgainBtn) checkAgainBtn.addEventListener('click', reconnectHost);
  if (getCompanionLink && /^https:\/\//.test(COMPANION_DOWNLOAD_URL)) {
    getCompanionLink.href = COMPANION_DOWNLOAD_URL;
    getCompanionLink.classList.remove('hidden');
  }
});

// 1. Tabs Navigation
function setupTabs() {
  tabBtns.forEach((btn, i) => {
    btn.addEventListener('keydown', (e) => {
      if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return;
      e.preventDefault();
      const next = tabBtns[(i + (e.key === 'ArrowRight' ? 1 : tabBtns.length - 1)) % tabBtns.length];
      switchTab(next.getAttribute('data-tab'));
      next.focus();
    });
    btn.addEventListener('click', () => {
      const targetId = btn.getAttribute('data-tab');
      switchTab(targetId);
    });
  });
}

function switchTab(tabId) {
  if (tabId === 'historyTab') api.runtime.sendMessage({ type: 'REFRESH_HISTORY' });
  tabBtns.forEach((b) => {
    const on = b.getAttribute('data-tab') === tabId;
    b.classList.toggle('active', on);
    b.setAttribute('aria-selected', String(on));
    b.tabIndex = on ? 0 : -1;
  });
  tabContents.forEach((c) => {
    c.classList.toggle('active', c.id === tabId);
  });
}

// 2. Format & Playlist Toggles
function setupFormatToggle() {
  formatMp4Radio.addEventListener('change', () => {
    videoQualityGroup.classList.remove('hidden');
    audioBitrateGroup.classList.add('hidden');
  });

  formatMp3Radio.addEventListener('change', () => {
    videoQualityGroup.classList.add('hidden');
    audioBitrateGroup.classList.remove('hidden');
  });
}

function setupPlaylistToggle() {
  playlistCheckbox.addEventListener('change', () => {
    playlistSuboptions.classList.toggle('hidden', !playlistCheckbox.checked);
  });
}

function setupStorageListeners() {
  // Load saved preferences
  api.storage.local.get(['downloadFolder', 'customFlags', 'maxConcurrent', 'standardDirs', 'defaultDownloadDir'], (res) => {
    if (res.standardDirs) {
      standardDirs = Object.assign(standardDirs, res.standardDirs);
    }
    if (res.downloadFolder) {
      downloadDirInput.value = res.downloadFolder;
      updateActivePresetChip(res.downloadFolder);
      updateSaveNote();
    } else if (res.defaultDownloadDir) {
      downloadDirInput.placeholder = res.defaultDownloadDir;
      if (dirHintText) dirHintText.textContent = `Default: ${truncate(res.defaultDownloadDir, 28)}`;
    } else if (standardDirs.downloads) {
      downloadDirInput.placeholder = standardDirs.downloads;
      if (dirHintText) dirHintText.textContent = `Default: ${truncate(standardDirs.downloads, 28)}`;
    }
    if (res.customFlags) customFlagsInput.value = res.customFlags;
    if (res.maxConcurrent) concurrencySelect.value = String(res.maxConcurrent);
  });

  // Request fresh standard directories from host
  api.runtime.sendMessage({ type: 'GET_STANDARD_DIRS' });

  // Save changes
  downloadDirInput.addEventListener('input', () => {
    const val = downloadDirInput.value.trim();
    api.storage.local.set({ downloadFolder: val });
    updateActivePresetChip(val);
    updateSaveNote();
  });

  downloadDirInput.addEventListener('change', () => {
    const val = downloadDirInput.value.trim();
    api.storage.local.set({ downloadFolder: val });
    updateActivePresetChip(val);
  });

  // Folder selection button (Browse...)
  if (browseDirBtn) {
    browseDirBtn.addEventListener('click', () => {
      browseDirBtn.disabled = true;
      setBrowseLabel('Choosing…');
      api.runtime.sendMessage({
        type: 'PICK_FOLDER',
        initialPath: downloadDirInput.value.trim()
      });
    });
  }

  // Quick preset chips (Downloads, Videos, Desktop)
  if (presetDownloadsBtn) {
    presetDownloadsBtn.addEventListener('click', () => selectPresetFolder('downloads'));
  }
  if (presetVideosBtn) {
    presetVideosBtn.addEventListener('click', () => selectPresetFolder('videos'));
  }
  if (presetDesktopBtn) {
    presetDesktopBtn.addEventListener('click', () => selectPresetFolder('desktop'));
  }

  customFlagsInput.addEventListener('change', () => {
    api.storage.local.set({ customFlags: customFlagsInput.value.trim() });
  });

  clearFlagsBtn.addEventListener('click', () => {
    customFlagsInput.value = '';
    api.storage.local.set({ customFlags: '' });
  });

  concurrencySelect.addEventListener('change', () => {
    const limit = parseInt(concurrencySelect.value, 10);
    api.runtime.sendMessage({ type: 'SET_CONCURRENCY', limit });
  });

  clearQueueBtn.addEventListener('click', () => {
    api.runtime.sendMessage({ type: 'CLEAR_QUEUE' });
  });

  clearHistoryBtn.addEventListener('click', () => {
    api.runtime.sendMessage({ type: 'CLEAR_HISTORY' });
  });

  // Manual cookie file picker (Mode B)
  if (manualCookieFileInput) {
    manualCookieFileInput.addEventListener('change', (e) => {
      const file = e.target.files[0];
      if (!file) return;
      const reader = new FileReader();
      reader.onload = (event) => {
        const text = event.target.result;
        if (text.includes('# Netscape HTTP Cookie File') || text.includes('\t')) {
          manualCookieContent = text;
          manualCookieFileStatus.textContent = `${file.name} (${(file.size / 1024).toFixed(1)} KB)`;
          clearCookieFileBtn.classList.remove('hidden');
          showToast('Netscape cookie file loaded.');
        } else {
          showToast('Invalid format: File must be in Netscape HTTP Cookie format.');
          manualCookieFileInput.value = '';
        }
      };
      reader.readAsText(file);
    });

    clearCookieFileBtn.addEventListener('click', () => {
      manualCookieContent = null;
      manualCookieFileInput.value = '';
      manualCookieFileStatus.textContent = 'No file chosen';
      clearCookieFileBtn.classList.add('hidden');
    });
  }

  startDownloadBtn.addEventListener('click', handleStartDownload);
}

function selectPresetFolder(key) {
  const targetPath = standardDirs[key] || (key === 'downloads' ? '~/Downloads' : key === 'videos' ? '~/Videos' : '~/Desktop');
  downloadDirInput.value = targetPath;
  api.storage.local.set({ downloadFolder: targetPath });
  updateActivePresetChip(targetPath);
  updateSaveNote();
  showToast(`Selected ${key}: ${truncate(targetPath, 30)}`);
}

function updateActivePresetChip(currentPath) {
  if (!currentPath) {
    [presetDownloadsBtn, presetVideosBtn, presetDesktopBtn].forEach((b) => b && b.classList.remove('active'));
    return;
  }
  const norm = currentPath.toLowerCase().replace(/\\/g, '/');
  const check = (btn, dirKey) => {
    if (!btn) return;
    const known = (standardDirs[dirKey] || '').toLowerCase().replace(/\\/g, '/');
    const isMatch = (known && norm === known) || norm.endsWith('/' + dirKey) || norm === '~/' + dirKey;
    btn.classList.toggle('active', !!isMatch);
  };
  check(presetDownloadsBtn, 'downloads');
  check(presetVideosBtn, 'videos');
  check(presetDesktopBtn, 'desktop');
}

// 3. Tab & Media Detection
async function loadActiveTab() {
  try {
    const tabs = await api.tabs.query({ active: true, currentWindow: true });
    if (tabs && tabs.length > 0) {
      const tab = tabs[0];
      currentTabId = tab.id;
      activeTabInfo = {
        url: tab.url || '',
        title: tab.title || 'Web Video'
      };
      mediaTitle.textContent = truncate(activeTabInfo.title, 80);
      sourceUrlPreview.textContent = hostnameOf(activeTabInfo.url);

      sourceSelect.addEventListener('change', () => {
        const val = sourceSelect.value;
        if (val === 'page' || val === 'auto') {
          mediaTitle.textContent = truncate(activeTabInfo.title, 80);
          sourceUrlPreview.textContent = hostnameOf(activeTabInfo.url);
        } else {
          const picked = detectedStreamsList.find((s) => s.url === val);
          mediaTitle.textContent = picked ? `${picked.type} stream` : 'Media on this page';
          sourceUrlPreview.textContent = hostnameOf(val);
        }
      });

      // Layer 3: Scan DOM for embedded <video> and <source> elements as fallback
      if (tab.url && (tab.url.startsWith('http://') || tab.url.startsWith('https://'))) {
        const { streams } = await scanDOMMedia(tab.id);
        updateStreamsDropdown(streams);
      }
    }
  } catch (e) {
    console.warn('Failed to query active tab:', e);
  }
}

async function scanDOMMedia(tabId) {
  try {
    const frames = await api.scripting.executeScript({
      target: { tabId, allFrames: true },
      func: () => {
        const streams = [];
        let playing = false;
        const players = document.querySelectorAll('video, audio');
        for (const player of players) {
          const active = !player.paused && !player.ended;
          playing ||= active;
          for (const url of [player.currentSrc, player.src, ...Array.from(player.querySelectorAll('source'), (s) => s.src)]) {
            if (url && /^https?:\/\//i.test(url)) streams.push({ url, type: player.tagName, playing: active && url === player.currentSrc });
          }
        }
        // A MediaSource player often exposes only a blob URL. Its frame can still see the playlists it loaded.
        if (players.length) {
          for (const entry of performance.getEntriesByType('resource')) {
            const url = new URL(entry.name, location.href);
            if (!/^https?:$/.test(url.protocol)) continue;
            if (/\.(?:m3u8|mpd)$/i.test(url.pathname)) streams.push({ url: url.href, type: /\.mpd$/i.test(url.pathname) ? 'DASH' : 'HLS' });
          }
        }
        return { playing, streams, origin: location.origin };
      }
    });
    const streams = [], playingFrames = [];
    for (const { frameId, result } of frames) {
      if (!result) continue;
      if (result.playing) playingFrames.push(frameId);
      for (const stream of result.streams) streams.push({ ...stream, frameId, origin: result.origin, referer: result.origin + '/' });
    }
    return { streams, playingFrames };
  } catch (_) {
    return { streams: [], playingFrames: [] }; // a restricted tab can still have network-detected sources
  }
}

// Prefer a playing element, then an adaptive master playlist. Never guess between different videos.
function automaticSource(streams, playingFrames) {
  const inPlayer = streams.filter((s) => playingFrames.includes(s.frameId));
  const candidates = inPlayer.length ? inPlayer : streams;
  const playing = candidates.filter((s) => s.playing);
  if (playing.length === 1) return playing[0];
  if (playing.length > 1) return null;
  const manifests = candidates.filter((s) => ['HLS', 'DASH'].includes(s.type) || /\.(m3u8|mpd)$/i.test(new URL(s.url).pathname));
  const masters = manifests.filter((s) => /\/(?:master\.m3u8|manifest\/video\.(?:m3u8|mpd))$/i.test(new URL(s.url).pathname));
  if (masters.length) {
    // Cloudflare can offer both HLS and DASH for one video. Prefer HLS for that same asset.
    const first = new URL(masters[0].url);
    if (masters.every((s) => {
      const u = new URL(s.url);
      return u.origin === first.origin && u.pathname.replace(/\.(mpd|m3u8)$/i, '') === first.pathname.replace(/\.(mpd|m3u8)$/i, '');
    })) {
      const newest = [...masters].sort((a, b) => (b.timestamp || 0) - (a.timestamp || 0));
      return newest.find((s) => /\.m3u8$/i.test(new URL(s.url).pathname)) || newest[0];
    }
  }
  if (manifests.length === 1) return manifests[0];
  if (candidates.length === 1 && /^(video|audio|mp4|webm)$/i.test(candidates[0].type)) return candidates[0];
  return null;
}

// 4. State Synchronization
function loadState() {
  // A progress event can arrive before the snapshot that builds its card.
  const updates = new Map();
  pendingQueueRead = updates;
  api.runtime.sendMessage({ type: 'GET_STATE', tabId: currentTabId }, (resp) => {
    if (resp) {
      if (pendingQueueRead === updates) {
        renderQueue(resp.activeJobs, resp.queuedJobs);
        renderHistory(resp.history);
        for (const [id, data] of updates) activeProgress.get(id)?.(data);
      }
      updateBootstrapStatus(resp.bootstrapStatus);
      streamRevision = resp.streamRevision;
      updateStreamsDropdown(resp.detectedStreams);
      if (resp.hostConnected) {
        updateHostStatus(true);
      } else if (!hostCheckedOnce) {
        // Try once to connect before showing the setup screen, so it does not flash.
        hostCheckedOnce = true;
        api.runtime.sendMessage({ type: 'RECONNECT_HOST' }, (recResp) => {
          updateHostStatus(!!(recResp && recResp.hostConnected));
        });
      } else {
        updateHostStatus(false);
      }
    }
    if (pendingQueueRead === updates) pendingQueueRead = null;
  });
}

function handleBackgroundMessage(msg) {
  if (msg.type === 'HOST_STATUS') {
    updateHostStatus(msg.connected);
    if (msg.defaultDownloadDir && !downloadDirInput.value) {
      downloadDirInput.placeholder = msg.defaultDownloadDir;
      if (dirHintText) dirHintText.textContent = `Default: ${truncate(msg.defaultDownloadDir, 28)}`;
    }
  } else if (msg.type === 'BOOTSTRAP_UPDATE') {
    updateBootstrapStatus(msg.status);
  } else if (msg.type === 'STATE_SNAPSHOT') {
    pendingQueueRead = null; // This broadcast supersedes any earlier queue read.
    updateHostStatus(msg.hostConnected);
    updateBootstrapStatus(msg.bootstrapStatus);
    renderQueue(msg.activeJobs, msg.queuedJobs);
    renderHistory(msg.history);
  } else if (msg.type === 'JOB_PROGRESS') {
    pendingQueueRead?.set(msg.job_id, msg.data);
    activeProgress.get(msg.job_id)?.(msg.data);
    if (streamRevision !== msg.streamRevision) {
      streamRevision = msg.streamRevision;
      api.runtime.sendMessage({ type: 'GET_STREAMS', tabId: currentTabId }, updateStreamsDropdown);
    }
  } else if (msg.type === 'JOB_COMPLETED') {
    loadState();
    showToast('Download finished.');
  } else if (msg.type === 'JOB_ERROR') {
    loadState();
    const errMsg = (msg.data && msg.data.message) ? msg.data.message : 'Something went wrong';
    showToast(errorToast(msg.data && msg.data.code, errMsg));
  } else if (msg.type === 'OPEN_FOLDER_RESULT') {
    if (!msg.data.ok) {
      showToast(msg.data.error || 'Failed to open directory');
    }
  } else if (msg.type === 'PICK_FOLDER_RESULT') {
    if (browseDirBtn) {
      browseDirBtn.disabled = false;
      setBrowseLabel('Choose…');
    }
    if (msg.ok && msg.path) {
      downloadDirInput.value = msg.path;
      api.storage.local.set({ downloadFolder: msg.path });
      updateActivePresetChip(msg.path);
      updateSaveNote();
      showToast(`Selected: ${truncate(msg.path, 30)}`);
    } else if (msg.error) {
      showToast(`Folder selection: ${msg.error}`);
    }
  } else if (msg.type === 'STANDARD_DIRS_RESULT') {
    if (msg.directories) {
      standardDirs = Object.assign(standardDirs, msg.directories);
      if (!downloadDirInput.value && standardDirs.downloads) {
        downloadDirInput.placeholder = standardDirs.downloads;
        if (dirHintText) dirHintText.textContent = `Default: ${truncate(standardDirs.downloads, 28)}`;
      }
      if (downloadDirInput.value) {
        updateActivePresetChip(downloadDirInput.value);
      }
    }
  }
}

function updateHostStatus(connected) {
  document.body.classList.toggle('is-disconnected', !connected);
  if (connected) {
    statusDot.className = 'status-dot connected';
    statusText.textContent = 'Connected';
  } else {
    statusDot.className = 'status-dot disconnected';
    statusText.textContent = 'Not connected';
  }
}

function updateBootstrapStatus(status) {
  if (!status || status.status === 'ready') {
    bootstrapBanner.classList.add('hidden');
    return;
  }
  bootstrapBanner.classList.remove('hidden');
  const failed = status.status === 'failed';
  bootstrapBanner.classList.toggle('failed', failed);
  bootstrapComponent.textContent = failed ? `Could not set up ${status.component || 'a download tool'}` : 'Getting Breebly ready…';
  bootstrapMessage.textContent = status.message || `Downloading ${status.component}...`;
  const pct = Math.min(100, Math.max(0, status.percent || 0));
  bootstrapProgressFill.style.width = `${pct}%`;
}

function updateStreamsDropdown(streams) {
  if (!streams || streams.length === 0) return;
  if (sourceGroup) sourceGroup.classList.remove('hidden');

  // Merge streams without duplicate URLs
  const currentUrls = new Set(detectedStreamsList.map((s) => s.url));
  streams.forEach((s) => {
    if (!currentUrls.has(s.url)) {
      detectedStreamsList.push(s);
      currentUrls.add(s.url);

      const opt = document.createElement('option');
      opt.value = s.url;
      opt.textContent = `[${s.type}] ${truncate(s.url, 40)}`;
      sourceSelect.appendChild(opt);
    }
  });
}

// 5. Job Creation
async function findTabSource() {
  const [tab, frameMedia, state] = await Promise.all([
    api.tabs.get(currentTabId), scanDOMMedia(currentTabId), api.runtime.sendMessage({ type: 'GET_STATE', tabId: currentTabId })
  ]);
  if (tab.url !== activeTabInfo.url) throw new Error('The page changed. Reopen Breebly on the video you want to save.');
  const byUrl = new Map();
  for (const s of [...frameMedia.streams, ...(state?.detectedStreams || [])]) {
    const previous = byUrl.get(s.url);
    byUrl.set(s.url, { ...previous, ...s, playing: !!(s.playing || previous?.playing) });
  }
  const candidates = [...byUrl.values()];
  updateStreamsDropdown(candidates);
  const usable = candidates.filter((s) => s.type !== 'STREAM');
  return { source: automaticSource(candidates, frameMedia.playingFrames), count: usable.length, playing: frameMedia.playingFrames.length > 0 };
}

function askForSource() {
  switchTab('downloadTab');
  sourceGroup.open = true;
  sourceSelect.focus();
  showToast('Several media sources were detected. Choose the video you want to save.');
}

async function handleStartDownload() {
  if (startDownloadBtn.disabled) return;
  const choice = sourceSelect.value;
  const isPlaylist = playlistCheckbox.checked;
  let source = detectedStreamsList.find((s) => s.url === choice);
  if (choice === 'auto' && !isPlaylist && currentTabId !== null) {
    startDownloadBtn.disabled = true;
    try {
      const found = await findTabSource();
      source = found.source;
      if (!source && found.count > 1) { askForSource(); return; }
    } catch (err) {
      showToast(err.message || 'Could not read this tab. Reopen Breebly and try again.');
      return;
    } finally {
      startDownloadBtn.disabled = false;
    }
  }
  const targetUrl = source?.url || activeTabInfo.url;

  if (!targetUrl || (!targetUrl.startsWith('http://') && !targetUrl.startsWith('https://'))) {
    showToast('Open a page with a video first, then try again.');
    return;
  }

  const format = formatMp4Radio.checked ? 'mp4' : 'mp3';
  const quality = format === 'mp4' ? qualitySelect.value : bitrateSelect.value;
  const playlistItems = isPlaylist ? playlistItemsInput.value.trim() : null;
  const playlistSubfolder = isPlaylist ? subfolderCheckbox.checked : true;
  const outputDir = downloadDirInput.value.trim();
  const passCookies = passCookiesCheckbox.checked;
  const customFlags = customFlagsInput.value.trim();

  const job = {
    url: targetUrl,
    page_url: activeTabInfo.url,
    source_type: source?.type,
    title: activeTabInfo.title || 'Video Download',
    format,
    quality,
    output_dir: outputDir,
    playlist: isPlaylist,
    playlist_items: playlistItems,
    playlist_subfolder: playlistSubfolder,
    pass_cookies: passCookies && !manualCookieContent,
    cookies: manualCookieContent || null,
    referer: source?.referer || null,
    origin: source?.origin || null,
    pass_headers: passHeadersCheckbox ? passHeadersCheckbox.checked : true,
    custom_flags: customFlags
  };

  api.runtime.sendMessage({ type: 'ENQUEUE_JOB', job }, (res) => {
    if (res && res.ok) {
      switchTab('queueTab');
      loadState();
    } else {
      showToast(res?.error || 'Could not save the download queue.');
    }
  });
}

// 6. Rendering Queue & History
function renderQueue(activeJobs = [], queuedJobs = []) {
  const total = activeJobs.length + queuedJobs.length;
  if (total > 0) {
    queueBadge.textContent = String(total);
    queueBadge.classList.remove('hidden');
  } else {
    queueBadge.classList.add('hidden');
  }

  activeProgress.clear();
  queueJobList.innerHTML = '';

  if (total === 0) {
    queueJobList.appendChild(emptyQueueMsg);
    emptyQueueMsg.classList.remove('hidden');
    return;
  }
  emptyQueueMsg.classList.add('hidden');

  // Render active jobs
  activeJobs.forEach((job) => {
    const card = createJobCard(job, true);
    queueJobList.appendChild(card);
  });

  // Render queued jobs
  queuedJobs.forEach((job) => {
    const card = createJobCard(job, false);
    queueJobList.appendChild(card);
  });
}

function createJobCard(job, isActive) {
  const card = document.createElement('div');
  card.className = 'job-card';

  const header = document.createElement('div');
  header.className = 'job-card-header';

  const title = document.createElement('span');
  title.className = 'job-title';
  title.textContent = job.title || job.url || 'Media Download';
  title.title = job.url || '';

  const formatStr = String(job.format || 'mp4').toUpperCase();
  const qualityStr = job.quality ? ` ${job.quality}` : '';
  const badge = document.createElement('span');
  badge.className = `job-badge ${String(job.format || 'mp4').toLowerCase()}`;
  badge.textContent = `${formatStr}${qualityStr}`;

  header.appendChild(title);
  header.appendChild(badge);
  card.appendChild(header);

  // Progress Bar
  const progContainer = document.createElement('div');
  progContainer.className = 'progress-bar-container';
  progContainer.setAttribute('role', 'progressbar');
  progContainer.setAttribute('aria-label', `Progress for ${job.title || 'download'}`);
  progContainer.setAttribute('aria-valuemin', '0');
  progContainer.setAttribute('aria-valuemax', '100');

  const progFill = document.createElement('div');
  progFill.className = 'progress-bar-fill';

  progContainer.appendChild(progFill);
  card.appendChild(progContainer);

  // Progress Info
  const info = document.createElement('div');
  info.className = 'job-progress-info';

  const statusSpan = document.createElement('span');

  const speedSpan = document.createElement('span');
  function setProgress({ percent, status, speed, eta }, defaultStatus = 'downloading') {
    progContainer.setAttribute('aria-valuenow', String(Math.round(percent || 0)));
    progFill.style.width = `${percent || 0}%`;
    statusSpan.textContent = status || defaultStatus;
    speedSpan.textContent = speed ? `${percent ? percent.toFixed(1) + '%' : ''} • ${speed} ${eta ? '• ETA ' + eta : ''}` : '';
  }
  if (isActive) {
    setProgress(job, 'Downloading...');
    activeProgress.set(job.job_id, setProgress);
  } else {
    setProgress({ status: 'Queued' });
    speedSpan.textContent = 'Up next';
  }

  info.appendChild(statusSpan);
  info.appendChild(speedSpan);
  card.appendChild(info);

  // Cancel Button
  const actions = document.createElement('div');
  actions.className = 'job-card-actions';

  const cancelBtn = document.createElement('button');
  cancelBtn.className = 'btn btn-secondary btn-cancel btn-sm';
  cancelBtn.setAttribute('aria-label', `Cancel ${job.title || 'download'}`);
  cancelBtn.textContent = 'Cancel';
  cancelBtn.addEventListener('click', () => {
    api.runtime.sendMessage({ type: 'CANCEL_JOB', job_id: job.job_id });
  });

  actions.appendChild(cancelBtn);
  card.appendChild(actions);

  return card;
}

// Only link to the recorded browsing page. A stream URL may contain short-lived credentials.
function servicePage(job) {
  try {
    if (job.source_type && job.page_url === job.url) return null;
    const page = new URL(job.page_url);
    if (!['http:', 'https:'].includes(page.protocol) || page.username || page.password) return null;
    if (/\.(?:m3u8|mpd|mp4|webm|m4s|ts)$/i.test(page.pathname)) return null;
    return page.href;
  } catch { return null; }
}

function renderHistory(hist = []) {
  historyJobList.innerHTML = '';
  if (!hist || hist.length === 0) {
    historyJobList.appendChild(emptyHistoryMsg);
    emptyHistoryMsg.classList.remove('hidden');
    return;
  }
  emptyHistoryMsg.classList.add('hidden');

  hist.forEach((job) => {
    const card = document.createElement('div');
    card.className = 'job-card';

    const header = document.createElement('div');
    header.className = 'job-card-header';

    const title = document.createElement('span');
    title.className = 'job-title';
    title.textContent = job.title || job.filename || job.url || 'Media Download';

    const rawStatus = job.status || job.state || 'completed';
    const statusStr = String(rawStatus).charAt(0).toUpperCase() + String(rawStatus).slice(1).toLowerCase();

    const statusBadge = document.createElement('span');
    statusBadge.className = `job-badge status-${String(rawStatus).toLowerCase()}`;
    statusBadge.textContent = statusStr;

    header.appendChild(title);
    header.appendChild(statusBadge);
    card.appendChild(header);

    // Details info
    const info = document.createElement('div');
    info.className = 'job-progress-info';
    if (['accepted', 'queued', 'downloading', 'merging'].includes(rawStatus)) {
      info.textContent = 'In progress in another browser or window.';
      card.appendChild(info);
      historyJobList.appendChild(card);
      return;
    }
    const confirmed = rawStatus === 'failed' && job.error_code === 'DRM_CONFIRMED';
    const possible = rawStatus === 'failed' && job.error_code === 'DRM_OR_PROTECTED_MEDIA';
    info.textContent = confirmed || possible || job.error_message ? failureSummary(job) : `Saved to ${job.output_dir || 'Downloads'}`;
    card.appendChild(info);

    // Actions
    const actions = document.createElement('div');
    actions.className = 'job-card-actions';

    if (confirmed || possible) {
      const page = servicePage(job);
      if (page) {
        const link = document.createElement('a');
        link.className = 'btn btn-secondary btn-sm';
        link.href = page;
        link.target = '_blank';
        link.rel = 'noopener noreferrer';
        link.textContent = 'Open on streaming service';
        actions.appendChild(link);
      }
      if (confirmed) {
        if (!page) info.textContent += ' Open the episode in the service’s app or website.';
        card.appendChild(actions);
        historyJobList.appendChild(card);
        return;
      }
    }
    if ((String(rawStatus).toLowerCase() === 'completed') && job.output_dir) {
      const openFolderBtn = document.createElement('button');
      openFolderBtn.className = 'btn btn-secondary btn-sm';
      openFolderBtn.textContent = 'Show in folder';
      openFolderBtn.addEventListener('click', () => {
        api.runtime.sendMessage({ type: 'OPEN_FOLDER', path: job.output_dir });
      });
      actions.appendChild(openFolderBtn);
    }

    const retryBtn = document.createElement('button');
    // Retry never turns on sign-in sharing by itself. When a download failed because the site wanted
    // a login, the button says so, and pressing it is the user's explicit choice for that one retry.
    const needsSignIn = !job.needs_cookie_file && job.error_code === 'AUTH_REQUIRED' && !job.pass_cookies;
    retryBtn.className = needsSignIn ? 'btn btn-primary btn-sm' : 'btn btn-secondary btn-sm';
    retryBtn.textContent = job.needs_cookie_file ? 'Retry with cookie file…' : (needsSignIn ? 'Retry with my sign-in' : 'Retry');
    const retry = async (cookieText) => {
      let source;
      if (job.error_code === 'MEDIA_SOURCE_NEEDED' && !job.playlist) {
        if ((job.page_url || job.url) !== activeTabInfo.url || currentTabId === null) {
          showToast('Open Breebly on the original video page to find its player.');
          return;
        }
        retryBtn.disabled = true;
        try {
          const found = await findTabSource();
          if (!found.source) {
            if (found.count > 1) askForSource();
            else showToast(found.playing ? 'Player found, but no downloadable source was visible.' : 'No active player or downloadable source was visible in this tab.');
            return;
          }
          source = found.source;
        } catch (err) {
          showToast(err.message || 'Could not read the original video tab.');
          return;
        } finally { retryBtn.disabled = false; }
      }
      api.runtime.sendMessage({
        type: 'ENQUEUE_JOB',
        job: {
          ...(cookieText ? { cookies: cookieText } : {}),
          url: source?.url || job.url,
          page_url: job.page_url || job.url,
          source_type: source ? source.type : job.source_type,
          title: job.title,
          format: job.format,
          quality: job.quality,
          output_dir: job.output_dir,
          pass_cookies: needsSignIn ? true : !!job.pass_cookies,
          // Everything else that defined the original job, so a retry is the same job and not a different one.
          pass_headers: job.pass_headers === true,
          referer: (source ? source.referer : job.referer) || null,
          origin: (source ? source.origin : job.origin) || null,
          playlist: !!job.playlist,
          playlist_items: job.playlist_items || null,
          playlist_subfolder: job.playlist_subfolder !== false,
          custom_flags: job.custom_flags || ''
        }
      }, (res) => {
        if (res?.ok) switchTab('queueTab');
        else showToast(res?.error || 'Could not save the download queue.');
      });
    };
    if (job.needs_cookie_file) {
      const picker = document.createElement('input');
      picker.type = 'file';
      picker.hidden = true;
      picker.addEventListener('change', async () => {
        const file = picker.files[0];
        if (!file) return;
        try {
          const text = await file.text();
          if (!text.includes('\t')) return showToast('Choose a Netscape cookie file.');
          retry(text);
        } catch (_) { showToast('Could not read that cookie file.'); }
        finally { picker.value = ''; }
      });
      retryBtn.addEventListener('click', () => picker.click());
      actions.appendChild(picker);
    } else {
      retryBtn.addEventListener('click', () => retry(null));
    }
    actions.appendChild(retryBtn);

    card.appendChild(actions);
    historyJobList.appendChild(card);
  });
}

function truncate(str, max) {
  if (str === undefined || str === null) return '';
  const text = String(str);
  return text.length <= max ? text : text.substring(0, max) + '...';
}

// Like truncate, but ends on a whole word when there is one in the second half of the allowance.
function truncateAtWord(str, max) {
  const text = truncate(str, Infinity);
  if (text.length <= max) return text;
  const cut = text.substring(0, max);
  const space = cut.lastIndexOf(' ');
  return (space > max / 2 ? cut.substring(0, space) : cut) + '...';
}

function showToast(msg) {
  toast.textContent = msg;
  toast.classList.remove('hidden');
  setTimeout(() => {
    toast.classList.add('hidden');
  }, 3500);
}


function setBrowseLabel(text) {
  const lbl = browseDirBtn && browseDirBtn.querySelector('.lbl');
  if (lbl) lbl.textContent = text;
}

// Ask the background worker to (re)connect to the desktop companion.
function reconnectHost() {
  statusText.textContent = 'Connecting…';
  if (checkAgainBtn) { checkAgainBtn.disabled = true; checkAgainBtn.textContent = 'Checking…'; }
  api.runtime.sendMessage({ type: 'RECONNECT_HOST' }, (resp) => {
    if (checkAgainBtn) { checkAgainBtn.disabled = false; checkAgainBtn.textContent = 'Check again'; }
    const ok = !!(resp && resp.hostConnected);
    updateHostStatus(ok);
    showToast(ok ? 'Companion connected.' : 'Still cannot reach the Breebly desktop companion. Check that it is installed and running.');
  });
}

function hostnameOf(url) {
  try { return new URL(url).hostname.replace(/^www\./, ''); } catch (_) { return url || ''; }
}

// One-line summary of where files go, shown under the Download button.
function updateSaveNote() {
  if (!saveNote) return;
  const dir = downloadDirInput.value.trim();
  saveNote.textContent = dir ? `Saves to ${truncate(dir, 34)}` : 'Saves to your Downloads folder';
}

// Short, complete sentences for toasts. The full explanation stays on the failed item in History.
function errorToast(code, message) {
  if (code === 'AUTH_REQUIRED') return 'This video needs your sign-in. Open History to retry.';
  if (code === 'DRM_CONFIRMED') return 'This video is protected. See History for offline viewing options.';
  if (code === 'DRM_OR_PROTECTED_MEDIA') return 'This video may be protected. See History for options.';
  if (code === 'MEDIA_SOURCE_NEEDED') return 'No downloadable video was found. Open History to retry.';
  if (code === 'CANCELLED') return 'Download cancelled.';
  const detail = truncateAtWord(message, 60);
  return detail ? `Could not finish: ${detail}` : 'Could not finish this download.';
}

// One-line reason shown on a failed History item.
function failureSummary(job) {
  if (job.error_code === 'AUTH_REQUIRED') {
    return job.pass_cookies
      ? 'Your sign-in did not work. Sign in again on the site, then retry.'
      : 'Needs your sign-in to save this.';
  }
  if (job.error_code === 'DRM_CONFIRMED') return 'This video is protected. If the streaming service offers offline viewing, use Download in its app.';
  if (job.error_code === 'DRM_OR_PROTECTED_MEDIA') return 'This video may be protected. You can retry or check the service’s app for offline viewing.';
  return job.error_message ? `Could not finish: ${job.error_message}` : 'Could not finish this download.';
}
