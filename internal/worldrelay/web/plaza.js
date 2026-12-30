(function () {
  'use strict';

  const POLL_MS = 5000;
  const REACT_COOLDOWN_MS = 1200;
  const FATAL_CODES = new Set([4001, 4003, 4004, 4029]);

  const el = (id) => document.getElementById(id);
  const cfg = window.__ROAMI_RELAY_CONFIG__ || {};

  const state = {
    route: { view: 'plaza', cityId: '', invite: '' },
    cities: [],
    pollTimer: null,
    ws: null,
    pingTimer: null,
    reconnectTimer: null,
    reconnectAttempt: 0,
    fatalClosed: false,
    snapshot: null,
    visitorCount: 1,
    diorama: null,
    lastReactAt: 0,
  };

  function getBaseOrigin() {
    const pub = String(cfg.publicUrl || '').trim().replace(/\/+$/, '');
    return pub || window.location.origin;
  }

  function getRelayHostWsUrl() {
    const base = getBaseOrigin()
      .replace(/^https:\/\//i, 'wss://')
      .replace(/^http:\/\//i, 'ws://');
    return `${base}/api/city-relay/host/register`;
  }

  function buildVisitWsUrl(cityId, invite) {
    const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const base = `${proto}//${window.location.host}/api/city-relay/visit/${encodeURIComponent(cityId)}`;
    return invite ? `${base}?inviteCode=${encodeURIComponent(invite)}` : base;
  }

  function copyText(text, labelEl, fallbackLabel) {
    const done = () => {
      if (!labelEl) return;
      labelEl.textContent = 'Copied';
      setTimeout(() => { labelEl.textContent = fallbackLabel; }, 1600);
    };
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(done).catch(() => fallbackCopy(text, done));
      return;
    }
    fallbackCopy(text, done);
  }

  function fallbackCopy(text, onDone) {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    try {
      if (document.execCommand('copy')) onDone();
    } catch (_) {}
    document.body.removeChild(ta);
  }

  function parseRoute() {
    const search = new URLSearchParams(window.location.search);
    const qCity = (search.get('city') || '').trim();
    const qInvite = (search.get('invite') || search.get('inviteCode') || '').trim();
    const rawHash = window.location.hash.replace(/^#/, '');
    const [hashPath, hashQuery] = rawHash.split('?');
    const hParams = new URLSearchParams(hashQuery || '');
    const m = /^\/visit\/([^/]+)/.exec(hashPath || '');
    if (m) {
      return {
        view: 'visit',
        cityId: decodeURIComponent(m[1]),
        invite: (hParams.get('invite') || hParams.get('inviteCode') || qInvite).trim(),
      };
    }
    if (qCity) {
      return { view: 'visit', cityId: qCity, invite: qInvite };
    }
    return { view: 'plaza', cityId: '', invite: '' };
  }

  function navigateToPlaza() {
    if (window.location.search) {
      window.history.replaceState(null, '', '/#/');
    } else {
      window.location.hash = '#/';
    }
    applyRoute();
  }

  function navigateToCity(cityId, invite) {
    const id = encodeURIComponent(cityId.trim());
    const q = invite && invite.trim() ? `?invite=${encodeURIComponent(invite.trim())}` : '';
    window.location.hash = `#/visit/${id}${q}`;
  }

  function formatClock(clock) {
    if (clock && typeof clock.hour === 'number') {
      const hh = String(Math.floor(((clock.hour % 24) + 24) % 24)).padStart(2, '0');
      const mm = String(Math.floor((Number(clock.minute) || 0) % 60)).padStart(2, '0');
      return `${hh}:${mm}`;
    }
    const d = new Date();
    return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
  }

  /* ---- Plaza view ---- */
  function renderPlaza() {
    const filter = (el('plaza-search').value || '').trim().toLowerCase();
    const grid = el('cities-grid');
    const empty = el('plaza-empty');
    const filtered = state.cities.filter((c) => {
      if (!filter) return true;
      return (
        String(c.cityName || '').toLowerCase().includes(filter) ||
        String(c.handle || '').toLowerCase().includes(filter) ||
        String(c.cityId || '').toLowerCase().includes(filter)
      );
    });

    const totalVisitors = state.cities.reduce((sum, c) => sum + (Number(c.visitorCount) || 0), 0);
    el('stat-cities').textContent = String(state.cities.length);
    el('stat-visitors').textContent = String(totalVisitors);
    el('empty-relay-url').textContent = getRelayHostWsUrl();

    grid.textContent = '';
    if (filtered.length === 0) {
      empty.classList.remove('hidden');
      return;
    }
    empty.classList.add('hidden');

    for (const city of filtered) {
      const card = document.createElement('button');
      card.type = 'button';
      card.className = 'city-card';
      card.addEventListener('click', () => navigateToCity(city.cityId, ''));

      const head = document.createElement('div');
      head.className = 'city-card-head';
      const titleWrap = document.createElement('div');
      const name = document.createElement('h3');
      name.className = 'city-card-name';
      name.textContent = city.cityName || 'Roami City';
      const handle = document.createElement('div');
      handle.className = 'city-card-handle';
      handle.textContent = `@${city.handle || 'mayor'}`;
      titleWrap.append(name, handle);

      const lv = document.createElement('span');
      lv.className = 'city-level-badge';
      lv.textContent = `Lv ${city.level || 1}`;
      head.append(titleWrap, lv);

      const metrics = document.createElement('div');
      metrics.className = 'city-metrics';
      const addMetric = (val, key) => {
        const box = document.createElement('div');
        box.className = 'metric-box';
        const v = document.createElement('span');
        v.className = 'metric-val';
        v.textContent = String(val);
        const k = document.createElement('span');
        k.className = 'metric-key';
        k.textContent = key;
        box.append(v, k);
        metrics.append(box);
      };
      addMetric(city.livability ?? '--', 'Livability');
      addMetric(city.buildingCount ?? 0, 'Buildings');
      addMetric(`${city.visitorCount ?? 0}/${city.maxVisitors ?? 20}`, 'Visitors');

      const foot = document.createElement('div');
      foot.className = 'city-card-foot';
      const idText = document.createElement('span');
      idText.textContent = `${city.unlockedDistrictCount || 1} districts`;
      const cta = document.createElement('span');
      cta.className = 'city-card-cta';
      cta.textContent = 'Enter City';
      foot.append(idText, cta);

      card.append(head, metrics, foot);
      grid.append(card);
    }
  }

  async function fetchCities() {
    if (state.route.view !== 'plaza' || document.hidden) return;
    try {
      const resp = await fetch('/api/city-relay/cities', { cache: 'no-store' });
      if (!resp.ok) return;
      const body = await resp.json();
      state.cities = Array.isArray(body.cities) ? body.cities : [];
      renderPlaza();
    } catch (_) {
      // Keep previous list during transient network errors.
    }
  }

  function startPlazaPolling() {
    stopPlazaPolling();
    fetchCities();
    state.pollTimer = setInterval(fetchCities, POLL_MS);
  }

  function stopPlazaPolling() {
    if (state.pollTimer) {
      clearInterval(state.pollTimer);
      state.pollTimer = null;
    }
  }

  /* ---- Visit view ---- */
  function setConnDot(kind) {
    const dot = el('visit-conn-dot');
    dot.className = `status-dot ${kind}`;
  }

  function showOverlay(title, message, allowRetry) {
    el('overlay-title').textContent = title;
    el('overlay-message').textContent = message;
    el('overlay-retry-btn').classList.toggle('hidden', !allowRetry);
    el('visit-overlay').classList.remove('hidden');
  }

  function hideOverlay() {
    el('visit-overlay').classList.add('hidden');
  }

  function updateVisitHud() {
    const s = state.snapshot || {};
    el('visit-city-name').textContent = s.cityName || state.route.cityId || 'Roami City';
    el('visit-handle').textContent = `@${s.handle || 'mayor'}`;
    el('visit-level').textContent = `Lv ${s.level || s.cityLevel || 1}`;
    el('visit-livability').textContent = `Livability ${s.livability ?? '--'}`;
    el('visit-visitors').textContent = `${state.visitorCount} visiting`;
    el('visit-clock').textContent = formatClock(s.worldClock);
    const bCount = Array.isArray(s.placements) ? s.placements.length : 0;
    const dCount = Array.isArray(s.unlockedDistricts) ? Math.max(1, s.unlockedDistricts.length) : 1;
    el('visit-buildings').textContent = `${bCount} building${bCount === 1 ? '' : 's'}`;
    el('visit-districts').textContent = `${dCount} district${dCount === 1 ? '' : 's'}`;
  }

  function mergeDelta(delta) {
    if (!state.snapshot) return;
    const s = state.snapshot;
    if (typeof delta.version === 'number') s.version = delta.version;
    if (typeof delta.cityLevel === 'number') s.level = delta.cityLevel;
    if (typeof delta.level === 'number') s.level = delta.level;
    if (typeof delta.livability === 'number') s.livability = delta.livability;
    if (delta.cityName) s.cityName = delta.cityName;

    if (Array.isArray(delta.unlockedDistricts)) {
      s.unlockedDistricts = delta.unlockedDistricts.slice();
    } else if (delta.districtId) {
      s.unlockedDistricts = Array.from(new Set([...(s.unlockedDistricts || []), delta.districtId]));
    }

    const byId = new Map((s.placements || []).map((p) => [p.id, p]));
    if (Array.isArray(delta.removedPlacementIds)) {
      for (const id of delta.removedPlacementIds) byId.delete(id);
    }
    if (delta.op === 'remove' && delta.buildingId) byId.delete(delta.buildingId);
    if (Array.isArray(delta.addedPlacements)) {
      for (const p of delta.addedPlacements) if (p && p.id) byId.set(p.id, p);
    }
    if (Array.isArray(delta.updatedPlacements)) {
      for (const p of delta.updatedPlacements) if (p && p.id) byId.set(p.id, p);
    }
    if (delta.placement && delta.placement.id) {
      byId.set(delta.placement.id, delta.placement);
    }
    s.placements = Array.from(byId.values());

    if (Array.isArray(delta.roads)) {
      s.roads = delta.roads.slice();
    } else if (Array.isArray(delta.roadsAdd) || Array.isArray(delta.roadsRemove)) {
      const roadMap = new Map((s.roads || []).map((r) => [`${r.x},${r.z}`, r]));
      for (const r of delta.roadsRemove || []) roadMap.delete(`${r.x},${r.z}`);
      for (const r of delta.roadsAdd || []) roadMap.set(`${r.x},${r.z}`, r);
      s.roads = Array.from(roadMap.values());
    }

    if (state.diorama) state.diorama.setSnapshot(s, true);
    updateVisitHud();
  }

  function closeVisitSocket() {
    clearTimeout(state.reconnectTimer);
    clearInterval(state.pingTimer);
    state.reconnectTimer = null;
    state.pingTimer = null;
    if (state.ws) {
      const old = state.ws;
      state.ws = null;
      old.onopen = old.onmessage = old.onerror = old.onclose = null;
      try { old.close(1000, 'leave'); } catch (_) {}
    }
  }

  function connectVisit() {
    closeVisitSocket();
    state.fatalClosed = false;
    setConnDot('connecting');
    hideOverlay();

    const { cityId, invite } = state.route;
    const ws = new WebSocket(buildVisitWsUrl(cityId, invite));
    state.ws = ws;

    ws.onopen = () => {
      state.reconnectAttempt = 0;
      setConnDot('live');
      const join = { type: 'visit.join', cityId };
      if (invite) join.inviteCode = invite;
      ws.send(JSON.stringify(join));
      state.pingTimer = setInterval(() => {
        if (ws.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: 'visit.ping', ts: Date.now() }));
        }
      }, 25000);
    };

    ws.onmessage = (ev) => {
      let msg;
      try { msg = JSON.parse(ev.data); } catch (_) { return; }
      switch (msg.type) {
        case 'relay.joined':
          state.visitorCount = msg.visitorCount || state.visitorCount;
          if (!state.snapshot) {
            el('visit-city-name').textContent = msg.cityName || cityId;
            el('visit-handle').textContent = `@${msg.handle || 'mayor'}`;
          }
          updateVisitHud();
          break;
        case 'visit.presence':
        case 'relay.visitor_count':
          if (typeof msg.visitorCount === 'number') {
            state.visitorCount = msg.visitorCount;
            updateVisitHud();
          }
          break;
        case 'city.snapshot': {
          const snap = msg.snapshot || msg.data || msg.payload;
          if (snap && typeof snap === 'object') {
            const hadSnap = Boolean(state.snapshot);
            state.snapshot = snap;
            if (state.diorama) state.diorama.setSnapshot(snap, hadSnap);
            updateVisitHud();
          }
          break;
        }
        case 'city.delta':
          mergeDelta(msg.delta || msg.data || msg.payload || msg);
          break;
        case 'visit.react':
          if (state.diorama && msg.kind) state.diorama.triggerReaction(msg.kind);
          break;
        case 'host.offline':
          state.fatalClosed = true;
          setConnDot('offline');
          showOverlay('City Offline', msg.reason || 'The host city went offline.', false);
          break;
        case 'visit.error':
        case 'relay.error':
          state.fatalClosed = true;
          setConnDot('offline');
          showOverlay('Unable to Visit', msg.message || msg.code || 'Access denied.', msg.code !== 'INVITE_REJECTED');
          break;
      }
    };

    ws.onclose = (ev) => {
      clearInterval(state.pingTimer);
      state.pingTimer = null;
      if (state.route.view !== 'visit' || state.ws !== ws) return;
      state.ws = null;

      if (state.fatalClosed || FATAL_CODES.has(ev.code)) {
        setConnDot('offline');
        if (el('visit-overlay').classList.contains('hidden')) {
          const msgByCode = {
            4003: 'Invalid or missing invite code for this city.',
            4004: 'This city is currently offline.',
            4029: 'This city has reached its visitor limit.',
            4001: 'Unauthorized visitor session.',
          };
          showOverlay('Disconnected', msgByCode[ev.code] || 'Connection closed by relay.', ev.code === 4029);
        }
        return;
      }

      setConnDot('connecting');
      const delay = Math.min(15000, 1000 * Math.pow(2, state.reconnectAttempt++));
      state.reconnectTimer = setTimeout(() => {
        if (state.route.view === 'visit') connectVisit();
      }, delay);
    };
  }

  function enterVisitView() {
    stopPlazaPolling();
    el('plaza-view').classList.add('hidden');
    el('visit-view').classList.remove('hidden');
    state.snapshot = null;
    state.visitorCount = 1;
    updateVisitHud();

    if (!state.diorama) {
      const tip = el('diorama-tooltip');
      state.diorama = new window.RoamiDiorama(el('diorama-canvas'), {
        onHover(hit) {
          if (!hit) {
            tip.classList.add('hidden');
            return;
          }
          const b = hit.building;
          tip.textContent = '';
          const title = document.createElement('strong');
          title.textContent = b.modelId || 'Building';
          const coords = document.createElement('span');
          coords.textContent = `(${b.x}, ${b.z})  ${hit.fp.w}x${hit.fp.h}  T${b.tier || 1}`;
          tip.append(title, coords);
          tip.style.left = `${Math.min(window.innerWidth - 220, hit.x + 14)}px`;
          tip.style.top = `${Math.max(12, hit.y - 44)}px`;
          tip.classList.remove('hidden');
        },
      });
    } else {
      state.diorama.resize();
      state.diorama.setSnapshot(null, false);
    }

    connectVisit();
  }

  function enterPlazaView() {
    closeVisitSocket();
    el('visit-view').classList.add('hidden');
    el('plaza-view').classList.remove('hidden');
    el('diorama-tooltip').classList.add('hidden');
    hideOverlay();
    startPlazaPolling();
  }

  function applyRoute() {
    state.route = parseRoute();
    if (state.route.view === 'visit' && state.route.cityId) {
      enterVisitView();
    } else {
      enterPlazaView();
    }
  }

  function bindEvents() {
    el('copy-relay-btn').addEventListener('click', () => {
      copyText(getRelayHostWsUrl(), el('copy-relay-label'), 'Copy Relay WS URL');
    });
    el('empty-copy-btn').addEventListener('click', () => {
      copyText(getRelayHostWsUrl(), el('empty-copy-btn'), 'Copy');
    });
    el('plaza-search').addEventListener('input', renderPlaza);
    el('direct-visit-form').addEventListener('submit', (e) => {
      e.preventDefault();
      const cityId = el('direct-city-id').value.trim();
      const invite = el('direct-invite-code').value.trim();
      if (cityId) navigateToCity(cityId, invite);
    });

    el('visit-back-btn').addEventListener('click', navigateToPlaza);
    el('overlay-plaza-btn').addEventListener('click', navigateToPlaza);
    el('overlay-retry-btn').addEventListener('click', connectVisit);
    el('visit-share-btn').addEventListener('click', () => {
      const id = encodeURIComponent(state.route.cityId);
      const q = state.route.invite ? `?invite=${encodeURIComponent(state.route.invite)}` : '';
      const url = `${getBaseOrigin()}/#/visit/${id}${q}`;
      copyText(url, el('visit-share-label'), 'Share');
    });

    el('zoom-in-btn').addEventListener('click', () => state.diorama && state.diorama.zoomBy(1.2));
    el('zoom-out-btn').addEventListener('click', () => state.diorama && state.diorama.zoomBy(0.83));
    el('zoom-reset-btn').addEventListener('click', () => state.diorama && state.diorama.resetCamera());

    const reactBtns = Array.from(document.querySelectorAll('.react-btn'));
    for (const btn of reactBtns) {
      btn.addEventListener('click', () => {
        const now = Date.now();
        if (now - state.lastReactAt < REACT_COOLDOWN_MS) return;
        if (!state.ws || state.ws.readyState !== WebSocket.OPEN) return;
        state.lastReactAt = now;
        const kind = btn.getAttribute('data-react');
        state.ws.send(JSON.stringify({
          type: 'visit.react',
          cityId: state.route.cityId,
          kind,
          ts: now,
        }));
        for (const b of reactBtns) b.disabled = true;
        setTimeout(() => {
          for (const b of reactBtns) b.disabled = false;
        }, REACT_COOLDOWN_MS);
      });
    }

    document.addEventListener('visibilitychange', () => {
      if (!document.hidden && state.route.view === 'plaza') fetchCities();
    });
    window.addEventListener('hashchange', applyRoute);
  }

  bindEvents();
  applyRoute();
})();
