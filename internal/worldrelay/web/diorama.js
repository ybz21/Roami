(function () {
  'use strict';

  const CATEGORY_PALETTE = {
    residential: { top: '#f2b880', left: '#d48d59', right: '#b97445', roof: '#d6694a' },
    commercial:  { top: '#79c2ff', left: '#4998db', right: '#337ab8', roof: '#9ed6ff' },
    industrial:  { top: '#b8b2a6', left: '#8e887d', right: '#706b62', roof: '#d19a47' },
    energy:      { top: '#6fe0e8', left: '#34aebc', right: '#218796', roof: '#a8f6fa' },
    transport:   { top: '#b8a4ff', left: '#8772d6', right: '#6a55b8', roof: '#d8cdff' },
    park:        { top: '#77cf74', left: '#4ea854', right: '#3a8840', roof: '#9be28d' },
    landmark:    { top: '#ffd86b', left: '#dda83a', right: '#ba8422', roof: '#fff0a8' },
  };

  function classifyModel(modelId) {
    const id = String(modelId || '').toLowerCase();
    if (/energia|energy|power|solar|wind|compute|server|data|agua|water/.test(id)) return 'energy';
    if (/transporte|transport|skyport|airport|helipad|station|rail|beira_rio|port|pier|veiculo/.test(id)) return 'transport';
    if (/parque|park|vegetacao|tree|forest|garden|lazer|agro|terreno|mata|horta/.test(id)) return 'park';
    if (/publico|landmark|monument|tower|hall|museum|library|stadium|civic|plaza/.test(id)) return 'landmark';
    if (/industrial|factory|warehouse|obra|residuo|plant/.test(id)) return 'industrial';
    if (/comercial|commercial|shop|store|loja|cafe|market|office|mall|hotel|posto/.test(id)) return 'commercial';
    return 'residential';
  }

  function footprintFor(b) {
    const w = Math.max(1, Number(b.w) || 1);
    const h = Math.max(1, Number(b.h) || 1);
    const rot = ((Number(b.rot) || 0) % 4 + 4) % 4;
    return (rot === 1 || rot === 3) ? { w: h, h: w } : { w, h };
  }

  function getDaylightTheme(worldClock) {
    let hour = new Date().getHours() + new Date().getMinutes() / 60;
    if (worldClock && typeof worldClock.hour === 'number') {
      hour = worldClock.hour + (Number(worldClock.minute) || 0) / 60;
    }
    const norm = ((hour % 24) + 24) % 24;
    if (norm >= 6 && norm < 8.5) {
      return { oceanA: '#226596', oceanB: '#194d78', tint: 'rgba(255, 196, 130, 0.08)', night: false };
    }
    if (norm >= 8.5 && norm < 17) {
      return { oceanA: '#1d7cb5', oceanB: '#135a8a', tint: 'rgba(255, 255, 255, 0)', night: false };
    }
    if (norm >= 17 && norm < 20) {
      return { oceanA: '#204c7a', oceanB: '#16355c', tint: 'rgba(255, 130, 80, 0.14)', night: false };
    }
    return { oceanA: '#0d2238', oceanB: '#081526', tint: 'rgba(10, 22, 48, 0.34)', night: true };
  }

  class RoamiDiorama {
    constructor(canvas, opts) {
      this.canvas = canvas;
      this.ctx = canvas.getContext('2d');
      this.onHover = (opts && opts.onHover) || function () {};
      this.snapshot = null;
      this.cam = { x: 0, y: 0, zoom: 1 };
      this.bounds = { minX: 44, maxX: 68, minZ: 44, maxZ: 68, cx: 56, cz: 56 };
      this.hitPolys = [];
      this.particles = [];
      this.drag = null;
      this.rafId = 0;
      this.destroyed = false;

      this._onResize = this.resize.bind(this);
      this._onPointerDown = this._handlePointerDown.bind(this);
      this._onPointerMove = this._handlePointerMove.bind(this);
      this._onPointerUp = this._handlePointerUp.bind(this);
      this._onWheel = this._handleWheel.bind(this);
      this._onLeave = () => this.onHover(null);

      window.addEventListener('resize', this._onResize);
      canvas.addEventListener('pointerdown', this._onPointerDown);
      window.addEventListener('pointermove', this._onPointerMove);
      window.addEventListener('pointerup', this._onPointerUp);
      canvas.addEventListener('wheel', this._onWheel, { passive: false });
      canvas.addEventListener('pointerleave', this._onLeave);

      this.resize();
      this._loop(performance.now());
    }

    resize() {
      const rect = this.canvas.getBoundingClientRect();
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      this.width = Math.max(1, Math.floor(rect.width));
      this.height = Math.max(1, Math.floor(rect.height));
      this.canvas.width = Math.floor(this.width * dpr);
      this.canvas.height = Math.floor(this.height * dpr);
      this.ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    }

    setSnapshot(snapshot, keepCamera) {
      this.snapshot = snapshot || null;
      this._computeBounds();
      if (!keepCamera) this.resetCamera();
    }

    resetCamera() {
      const span = Math.max(
        18,
        this.bounds.maxX - this.bounds.minX + 6,
        this.bounds.maxZ - this.bounds.minZ + 6
      );
      const fit = Math.min(this.width, this.height) / (span * 24);
      this.cam.zoom = Math.max(0.45, Math.min(2.2, fit));
      this.cam.x = 0;
      this.cam.y = 0;
    }

    zoomBy(factor) {
      this.cam.zoom = Math.max(0.35, Math.min(3.2, this.cam.zoom * factor));
    }

    triggerReaction(kind) {
      const cx = this.width * (0.35 + Math.random() * 0.3);
      const cy = this.height * (0.45 + Math.random() * 0.2);
      const colors = {
        applause: ['#ffd166', '#ff9f1c', '#fff3b0'],
        sparkle:  ['#6fe0e8', '#ffffff', '#9ed6ff'],
        heart:    ['#ff6b8b', '#ff8fa3', '#ffd6e0'],
        firework: ['#ff6b6b', '#ffd166', '#4ecdc4', '#a78bfa'],
      }[kind] || ['#79c2ff', '#ffffff'];
      const count = kind === 'firework' ? 26 : 16;
      for (let i = 0; i < count; i++) {
        const angle = (Math.PI * 2 * i) / count + (Math.random() - 0.5) * 0.4;
        const speed = kind === 'firework' ? 1.8 + Math.random() * 2.8 : 0.7 + Math.random() * 1.4;
        this.particles.push({
          kind,
          x: cx + (Math.random() - 0.5) * 32,
          y: cy + (Math.random() - 0.5) * 20,
          vx: Math.cos(angle) * speed,
          vy: (kind === 'firework' ? Math.sin(angle) * speed : -1.1 - Math.random() * 1.5),
          size: 5 + Math.random() * 5,
          life: 1,
          decay: 0.011 + Math.random() * 0.008,
          color: colors[i % colors.length],
        });
      }
    }

    _computeBounds() {
      const snap = this.snapshot;
      let minX = Infinity, maxX = -Infinity, minZ = Infinity, maxZ = -Infinity;
      const expand = (x, z) => {
        if (x < minX) minX = x;
        if (x > maxX) maxX = x;
        if (z < minZ) minZ = z;
        if (z > maxZ) maxZ = z;
      };
      if (snap && Array.isArray(snap.placements)) {
        for (const b of snap.placements) {
          const fp = footprintFor(b);
          expand(b.x, b.z);
          expand(b.x + fp.w, b.z + fp.h);
        }
      }
      if (snap && Array.isArray(snap.roads)) {
        for (const r of snap.roads) {
          expand(r.x, r.z);
          expand(r.x + 1, r.z + 1);
        }
      }
      if (!Number.isFinite(minX)) {
        minX = 48; maxX = 64; minZ = 48; maxZ = 64;
      }
      this.bounds = {
        minX: minX - 4,
        maxX: maxX + 4,
        minZ: minZ - 4,
        maxZ: maxZ + 4,
        cx: (minX + maxX) / 2,
        cz: (minZ + maxZ) / 2,
      };
    }

    _iso(gx, gz, elev) {
      const dx = gx - this.bounds.cx;
      const dz = gz - this.bounds.cz;
      const tw = 22 * this.cam.zoom;
      const th = 11 * this.cam.zoom;
      return {
        x: this.width * 0.5 + this.cam.x + (dx - dz) * (tw * 0.5),
        y: this.height * 0.52 + this.cam.y + (dx + dz) * (th * 0.5) - (elev || 0) * this.cam.zoom,
      };
    }

    _fillPoly(pts, fill, stroke) {
      const ctx = this.ctx;
      ctx.beginPath();
      ctx.moveTo(pts[0].x, pts[0].y);
      for (let i = 1; i < pts.length; i++) ctx.lineTo(pts[i].x, pts[i].y);
      ctx.closePath();
      ctx.fillStyle = fill;
      ctx.fill();
      if (stroke) {
        ctx.strokeStyle = stroke;
        ctx.lineWidth = 1;
        ctx.stroke();
      }
    }

    _drawBox(x, z, w, h, heightPx, pal, isPark) {
      const b0 = this._iso(x, z, 0);
      const b1 = this._iso(x + w, z, 0);
      const b2 = this._iso(x + w, z + h, 0);
      const b3 = this._iso(x, z + h, 0);
      const t0 = this._iso(x, z, heightPx);
      const t1 = this._iso(x + w, z, heightPx);
      const t2 = this._iso(x + w, z + h, heightPx);
      const t3 = this._iso(x, z + h, heightPx);

      if (isPark) {
        this._fillPoly([b0, b1, b2, b3], '#58b35d', 'rgba(30,75,38,0.35)');
        const c = this._iso(x + w * 0.5, z + h * 0.5, heightPx * 0.55);
        const r = Math.max(4, Math.min(w, h) * 5.2 * this.cam.zoom);
        this.ctx.beginPath();
        this.ctx.arc(c.x, c.y, r, 0, Math.PI * 2);
        this.ctx.fillStyle = pal.top;
        this.ctx.fill();
        return [b0, b1, b2, b3];
      }

      this._fillPoly([b3, b2, t2, t3], pal.left, 'rgba(0,0,0,0.16)');
      this._fillPoly([b1, b2, t2, t1], pal.right, 'rgba(0,0,0,0.2)');
      this._fillPoly([t0, t1, t2, t3], pal.top, 'rgba(255,255,255,0.18)');
      return [t0, t1, b1, b2, b3, t3];
    }

    _drawScene(now) {
      const ctx = this.ctx;
      const snap = this.snapshot;
      const theme = getDaylightTheme(snap && snap.worldClock);

      const bg = ctx.createLinearGradient(0, 0, 0, this.height);
      bg.addColorStop(0, theme.oceanA);
      bg.addColorStop(1, theme.oceanB);
      ctx.fillStyle = bg;
      ctx.fillRect(0, 0, this.width, this.height);

      // Animated ocean shimmer lines
      ctx.strokeStyle = 'rgba(180, 228, 255, 0.14)';
      ctx.lineWidth = 1.5;
      const t = now * 0.0012;
      for (let i = 0; i < 16; i++) {
        const y = ((i * 58 + (t * 14) % 58) % (this.height + 40)) - 20;
        const x = ((i * 193) % Math.max(200, this.width)) + Math.sin(t + i) * 18;
        ctx.beginPath();
        ctx.moveTo(x - 28, y);
        ctx.quadraticCurveTo(x, y - 4, x + 28, y);
        ctx.stroke();
      }

      // Coastal peninsula base: shoreline + sand + grass + cliff slab
      const { minX, maxX, minZ, maxZ } = this.bounds;
      const drawPad = (pad, elev, fill, stroke) => {
        const pts = [
          this._iso(minX - pad, minZ - pad, elev),
          this._iso(maxX + pad, minZ - pad, elev),
          this._iso(maxX + pad, maxZ + pad, elev),
          this._iso(minX - pad, maxZ + pad, elev),
        ];
        this._fillPoly(pts, fill, stroke);
        return pts;
      };

      const foamPulse = 2.4 + Math.sin(t * 2) * 0.25;
      drawPad(foamPulse, -3, 'rgba(170, 230, 255, 0.22)');
      const sand = drawPad(1.6, -1.5, '#dfc58c');
      const cliffL = [sand[3], sand[2], { x: sand[2].x, y: sand[2].y + 10 * this.cam.zoom }, { x: sand[3].x, y: sand[3].y + 10 * this.cam.zoom }];
      const cliffR = [sand[1], sand[2], { x: sand[2].x, y: sand[2].y + 10 * this.cam.zoom }, { x: sand[1].x, y: sand[1].y + 10 * this.cam.zoom }];
      this._fillPoly(cliffL, '#a88c5d');
      this._fillPoly(cliffR, '#8a7048');
      drawPad(0.4, 0, '#5ea85b', 'rgba(35, 78, 42, 0.28)');
      drawPad(-0.6, 0.2, '#69b563');

      // Roads
      if (snap && Array.isArray(snap.roads)) {
        for (const r of snap.roads) {
          const fill = r.kind === 'dirt' ? '#b38d62' : r.kind === 'bridge' ? '#8c7a6b' : '#4a5568';
          const pts = [
            this._iso(r.x, r.z, 0.5),
            this._iso(r.x + 1, r.z, 0.5),
            this._iso(r.x + 1, r.z + 1, 0.5),
            this._iso(r.x, r.z + 1, 0.5),
          ];
          this._fillPoly(pts, fill, 'rgba(20, 28, 38, 0.25)');
        }
      }

      // Buildings sorted back-to-front by painter's algorithm (x + z)
      this.hitPolys = [];
      if (snap && Array.isArray(snap.placements)) {
        const sorted = snap.placements.slice().sort((a, b) => {
          const fa = footprintFor(a);
          const fb = footprintFor(b);
          return (a.x + a.z + (fa.w + fa.h) * 0.5) - (b.x + b.z + (fb.w + fb.h) * 0.5);
        });
        for (const b of sorted) {
          const fp = footprintFor(b);
          const cat = classifyModel(b.modelId);
          const pal = CATEGORY_PALETTE[cat];
          const tier = Math.max(1, Number(b.tier) || 1);
          const hPx = (cat === 'park' ? 10 : 12 + tier * 9 + Math.min(fp.w, fp.h) * 3);
          const poly = this._drawBox(b.x, b.z, fp.w, fp.h, hPx, pal, cat === 'park');
          this.hitPolys.push({ building: b, fp, poly });
        }
      }

      if (theme.tint && theme.tint !== 'rgba(255, 255, 255, 0)') {
        ctx.fillStyle = theme.tint;
        ctx.fillRect(0, 0, this.width, this.height);
      }

      this._drawParticles();
    }

    _drawParticles() {
      const ctx = this.ctx;
      for (let i = this.particles.length - 1; i >= 0; i--) {
        const p = this.particles[i];
        p.x += p.vx;
        p.y += p.vy;
        if (p.kind === 'firework') p.vy += 0.04;
        p.life -= p.decay;
        if (p.life <= 0) {
          this.particles.splice(i, 1);
          continue;
        }
        ctx.save();
        ctx.globalAlpha = Math.max(0, p.life);
        ctx.fillStyle = p.color;
        ctx.translate(p.x, p.y);
        if (p.kind === 'heart') {
          const s = p.size * 0.6;
          ctx.beginPath();
          ctx.moveTo(0, s);
          ctx.bezierCurveTo(-s * 1.4, -s * 0.3, -s * 0.7, -s * 1.4, 0, -s * 0.4);
          ctx.bezierCurveTo(s * 0.7, -s * 1.4, s * 1.4, -s * 0.3, 0, s);
          ctx.fill();
        } else if (p.kind === 'sparkle') {
          const s = p.size;
          ctx.beginPath();
          ctx.moveTo(0, -s); ctx.lineTo(s * 0.32, -s * 0.32); ctx.lineTo(s, 0);
          ctx.lineTo(s * 0.32, s * 0.32); ctx.lineTo(0, s); ctx.lineTo(-s * 0.32, s * 0.32);
          ctx.lineTo(-s, 0); ctx.lineTo(-s * 0.32, -s * 0.32); ctx.closePath();
          ctx.fill();
        } else {
          ctx.beginPath();
          ctx.arc(0, 0, p.size * 0.55, 0, Math.PI * 2);
          ctx.fill();
        }
        ctx.restore();
      }
    }

    _loop(now) {
      if (this.destroyed) return;
      this._drawScene(now);
      this.rafId = requestAnimationFrame((ts) => this._loop(ts));
    }

    _pointInPoly(px, py, poly) {
      let inside = false;
      for (let i = 0, j = poly.length - 1; i < poly.length; j = i++) {
        const xi = poly[i].x, yi = poly[i].y;
        const xj = poly[j].x, yj = poly[j].y;
        if (((yi > py) !== (yj > py)) && px < ((xj - xi) * (py - yi)) / (yj - yi + 1e-6) + xi) {
          inside = !inside;
        }
      }
      return inside;
    }

    _handlePointerDown(e) {
      this.drag = { x: e.clientX, y: e.clientY, cx: this.cam.x, cy: this.cam.y };
      this.canvas.classList.add('dragging');
    }

    _handlePointerMove(e) {
      if (this.drag) {
        this.cam.x = this.drag.cx + (e.clientX - this.drag.x);
        this.cam.y = this.drag.cy + (e.clientY - this.drag.y);
        return;
      }
      const rect = this.canvas.getBoundingClientRect();
      const px = e.clientX - rect.left;
      const py = e.clientY - rect.top;
      for (let i = this.hitPolys.length - 1; i >= 0; i--) {
        if (this._pointInPoly(px, py, this.hitPolys[i].poly)) {
          this.onHover({
            building: this.hitPolys[i].building,
            fp: this.hitPolys[i].fp,
            x: px,
            y: py,
          });
          return;
        }
      }
      this.onHover(null);
    }

    _handlePointerUp() {
      this.drag = null;
      this.canvas.classList.remove('dragging');
    }

    _handleWheel(e) {
      e.preventDefault();
      this.zoomBy(e.deltaY < 0 ? 1.12 : 0.89);
    }

    destroy() {
      this.destroyed = true;
      cancelAnimationFrame(this.rafId);
      window.removeEventListener('resize', this._onResize);
      this.canvas.removeEventListener('pointerdown', this._onPointerDown);
      window.removeEventListener('pointermove', this._onPointerMove);
      window.removeEventListener('pointerup', this._onPointerUp);
      this.canvas.removeEventListener('wheel', this._onWheel);
      this.canvas.removeEventListener('pointerleave', this._onLeave);
    }
  }

  window.RoamiDiorama = RoamiDiorama;
})();
