/* LANParty Precision UI Kit — Zero-dependency SVG Icons, WebAudio Cues, & ISO 18004 QR Code SVG Generator */
(function () {
  'use strict';

  const SVG_NS = 'http://www.w3.org/2000/svg';

  /* 1. Crisp 1.9px-stroke Linear SVG Icon Set */
  const ICON_PATHS = {
    mic: '<path d="M12 2a3 3 0 0 0-3 3v7a3 3 0 0 0 6 0V5a3 3 0 0 0-3-3z"/><path d="M19 10v2a7 7 0 0 1-14 0v-2"/><line x1="12" y1="19" x2="12" y2="22"/>',
    micOff: '<line x1="2" y1="2" x2="22" y2="22"/><path d="M18.89 13.23A7.12 7.12 0 0 0 19 12v-2"/><path d="M5 10v2a7 7 0 0 0 12 5"/><path d="M15 9.34V5a3 3 0 0 0-5.68-1.33"/><path d="M9 9v3a3 3 0 0 0 5.12 2.12"/><line x1="12" y1="19" x2="12" y2="22"/>',
    headphones: '<path d="M3 18v-6a9 9 0 0 1 18 0v6"/><path d="M21 19a2 2 0 0 1-2 2h-1a2 2 0 0 1-2-2v-3a2 2 0 0 1 2-2h3z"/><path d="M3 19a2 2 0 0 0 2 2h1a2 2 0 0 0 2-2v-3a2 2 0 0 0-2-2H3z"/>',
    headphonesOff: '<path d="M21.14 15.52A2 2 0 0 1 21 16v3a2 2 0 0 1-2 2h-1a2 2 0 0 1-2-2v-3"/><path d="M3 18v-6a9 9 0 0 1 14.37-7.24"/><path d="M21 12a9 9 0 0 0-.42-2.72"/><path d="M3 19a2 2 0 0 0 2 2h1a2 2 0 0 0 2-2v-3a2 2 0 0 0-2-2H3z"/><line x1="2" y1="2" x2="22" y2="22"/>',
    sliders: '<line x1="4" y1="21" x2="4" y2="14"/><line x1="4" y1="10" x2="4" y2="3"/><line x1="12" y1="21" x2="12" y2="12"/><line x1="12" y1="8" x2="12" y2="3"/><line x1="20" y1="21" x2="20" y2="16"/><line x1="20" y1="12" x2="20" y2="3"/><line x1="1" y1="14" x2="7" y2="14"/><line x1="9" y1="8" x2="15" y2="8"/><line x1="17" y1="16" x2="23" y2="16"/>',
    volume: '<polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5"/><path d="M15.54 8.46a5 5 0 0 1 0 7.07"/><path d="M19.07 4.93a10 10 0 0 1 0 14.14"/>',
    volumeMute: '<polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5"/><line x1="23" y1="9" x2="17" y2="15"/><line x1="17" y1="9" x2="23" y2="15"/>',
    lock: '<rect x="3" y="11" width="18" height="11" rx="2" ry="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/>',
    box: '<path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z"/><polyline points="3.27 6.96 12 12.01 20.73 6.96"/><line x1="12" y1="22.08" x2="12" y2="12"/>',
    zap: '<polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2"/>',
    file: '<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/>',
    folder: '<path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"/>',
    qrcode: '<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><path d="M14 14h3v3h-3zM18 18h3v3h-3zM14 20h2M20 14v2"/>',
    gamepad: '<line x1="6" y1="12" x2="10" y2="12"/><line x1="8" y1="10" x2="8" y2="14"/><line x1="15" y1="13" x2="15.01" y2="13"/><line x1="18" y1="11" x2="18.01" y2="11"/><rect x="2" y="6" width="20" height="12" rx="3"/>',
    layers: '<polygon points="12 2 2 7 12 12 22 7 12 2"/><polyline points="2 17 12 22 22 17"/><polyline points="2 12 12 17 22 12"/>',
    save: '<path d="M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11l5 5v11a2 2 0 0 1-2 2z"/><polyline points="17 21 17 13 7 13 7 21"/><polyline points="7 3 7 8 15 8"/>',
    upload: '<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="17 8 12 3 7 8"/><line x1="12" y1="3" x2="12" y2="15"/>',
    bell: '<path d="M18 8A6 6 0 0 0 6 8c0 7-3 9-3 9h18s-3-2-3-9"/><path d="M13.73 21a2 2 0 0 1-3.46 0"/>',
    bellOff: '<path d="M13.73 21a2 2 0 0 1-3.46 0"/><path d="M18.63 13A17.89 17.89 0 0 1 18 8"/><path d="M6.26 6.26A5.86 5.86 0 0 0 6 8c0 7-3 9-3 9h14"/><path d="M18 8a6 6 0 0 0-9.33-5"/><line x1="1" y1="1" x2="23" y2="23"/>',
    activity: '<polyline points="22 12 18 12 15 21 9 3 6 12 2 12"/>',
    phoneOff: '<path d="M10.68 13.31a16 16 0 0 0 3.41 2.6l1.27-1.27a2 2 0 0 1 2.11-.45 12.84 12.84 0 0 0 2.81.7 2 2 0 0 1 1.72 2v3a2 2 0 0 1-2.18 2 19.79 19.79 0 0 1-8.63-3.07 19.42 19.42 0 0 1-3.33-2.67m-2.67-3.34a19.79 19.79 0 0 1-3.07-8.63A2 2 0 0 1 4.11 2h3a2 2 0 0 1 2 1.72 12.84 12.84 0 0 0 .7 2.81 2 2 0 0 1-.45 2.11L8.09 9.91"/><line x1="23" y1="1" x2="1" y2="23"/>'
  };

  function createIcon(name, size) {
    const px = size || 14;
    const svg = document.createElementNS(SVG_NS, 'svg');
    svg.setAttribute('width', String(px));
    svg.setAttribute('height', String(px));
    svg.setAttribute('viewBox', '0 0 24 24');
    svg.setAttribute('fill', 'none');
    svg.setAttribute('stroke', 'currentColor');
    svg.setAttribute('stroke-width', '1.9');
    svg.setAttribute('stroke-linecap', 'round');
    svg.setAttribute('stroke-linejoin', 'round');
    svg.setAttribute('aria-hidden', 'true');
    svg.classList.add('lp-ico');
    svg.innerHTML = ICON_PATHS[name] || ICON_PATHS.box;
    return svg;
  }

  function setButtonIconLabel(btn, iconName, text, size) {
    if (!btn) return;
    btn.textContent = '';
    if (iconName) btn.appendChild(createIcon(iconName, size || 13));
    if (text) {
      const span = document.createElement('span');
      span.textContent = text;
      btn.appendChild(span);
    }
  }

  /* 2. Tasteful Zero-Asset WebAudio Synthesized UI Cues */
  const SOUND_KEY = 'lanparty.sound_enabled';
  let soundEnabled = true;
  try {
    const saved = localStorage.getItem(SOUND_KEY);
    if (saved === '0') soundEnabled = false;
  } catch (_) {}

  let soundCtx = null;
  function getAudioCtx() {
    if (!soundEnabled) return null;
    const Ctx = window.AudioContext || window.webkitAudioContext;
    if (!Ctx) return null;
    if (!soundCtx) {
      try { soundCtx = new Ctx(); } catch (_) { return null; }
    }
    if (soundCtx.state === 'suspended' && typeof soundCtx.resume === 'function') {
      soundCtx.resume().catch(function () {});
    }
    return soundCtx;
  }

  function playToneSequence(notes) {
    const ctx = getAudioCtx();
    if (!ctx) return;
    const now = ctx.currentTime + 0.01;
    notes.forEach(function (n) {
      try {
        const osc = ctx.createOscillator();
        const gain = ctx.createGain();
        osc.type = n.type || 'sine';
        osc.frequency.setValueAtTime(n.freq, now + (n.delay || 0));
        const start = now + (n.delay || 0);
        const dur = n.dur || 0.09;
        const vol = n.vol || 0.055;
        gain.gain.setValueAtTime(0.0001, start);
        gain.gain.exponentialRampToValueAtTime(vol, start + 0.012);
        gain.gain.exponentialRampToValueAtTime(0.0001, start + dur);
        osc.connect(gain);
        gain.connect(ctx.destination);
        osc.start(start);
        osc.stop(start + dur + 0.02);
      } catch (_) {}
    });
  }

  const LPSound = {
    isEnabled: function () { return soundEnabled; },
    setEnabled: function (on) {
      soundEnabled = !!on;
      try { localStorage.setItem(SOUND_KEY, soundEnabled ? '1' : '0'); } catch (_) {}
      return soundEnabled;
    },
    voiceJoin: function () {
      playToneSequence([
        { freq: 523.25, delay: 0, dur: 0.08, vol: 0.05 },
        { freq: 659.25, delay: 0.065, dur: 0.11, vol: 0.055 }
      ]);
    },
    voiceLeave: function () {
      playToneSequence([
        { freq: 587.33, delay: 0, dur: 0.075, vol: 0.045 },
        { freq: 440.0, delay: 0.06, dur: 0.11, vol: 0.045 }
      ]);
    },
    voiceFailover: function () {
      playToneSequence([
        { freq: 440.0, type: 'triangle', delay: 0, dur: 0.08, vol: 0.05 },
        { freq: 392.0, type: 'triangle', delay: 0.10, dur: 0.10, vol: 0.05 }
      ]);
    },
    offerReceived: function () {
      playToneSequence([
        { freq: 698.46, delay: 0, dur: 0.07, vol: 0.05 },
        { freq: 880.0, delay: 0.075, dur: 0.12, vol: 0.055 }
      ]);
    },
    transferDone: function () {
      playToneSequence([
        { freq: 587.33, delay: 0, dur: 0.07, vol: 0.045 },
        { freq: 783.99, delay: 0.065, dur: 0.08, vol: 0.05 },
        { freq: 1046.5, delay: 0.135, dur: 0.14, vol: 0.055 }
      ]);
    }
  };

  /* 3. Zero-dependency ISO/IEC 18004 QR Code Generator (Byte Mode, EC Level M, Versions 1..15) */
  const GF_EXP = new Uint8Array(512);
  const GF_LOG = new Uint8Array(256);
  (function initGF() {
    let x = 1;
    for (let i = 0; i < 255; i++) {
      GF_EXP[i] = x;
      GF_LOG[x] = i;
      x <<= 1;
      if (x & 0x100) x ^= 0x11d;
    }
    for (let i = 255; i < 512; i++) GF_EXP[i] = GF_EXP[i - 255];
  })();

  function gfMul(a, b) {
    if (a === 0 || b === 0) return 0;
    return GF_EXP[GF_LOG[a] + GF_LOG[b]];
  }

  function rsGeneratorPoly(ecCount) {
    let poly = [1];
    for (let i = 0; i < ecCount; i++) {
      const next = new Array(poly.length + 1).fill(0);
      const factor = GF_EXP[i];
      for (let j = 0; j < poly.length; j++) {
        next[j] ^= poly[j];
        next[j + 1] ^= gfMul(poly[j], factor);
      }
      poly = next;
    }
    return poly;
  }

  function rsCompute(data, ecCount) {
    const gen = rsGeneratorPoly(ecCount);
    const rem = new Uint8Array(ecCount);
    for (let i = 0; i < data.length; i++) {
      const factor = data[i] ^ rem[0];
      for (let j = 0; j < ecCount - 1; j++) {
        rem[j] = rem[j + 1] ^ gfMul(gen[j + 1], factor);
      }
      rem[ecCount - 1] = gfMul(gen[ecCount], factor);
    }
    return rem;
  }

  // Error Correction Level M parameters for Versions 1..15:
  // [ecPerBlock, g1Blocks, g1Data, g2Blocks, g2Data]
  const QR_M_SPECS = [
    null,
    [10, 1, 16, 0, 0],   // V1  (21x21)
    [16, 1, 28, 0, 0],   // V2  (25x25)
    [26, 1, 44, 0, 0],   // V3  (29x29)
    [18, 2, 32, 0, 0],   // V4  (33x33)
    [24, 2, 43, 0, 0],   // V5  (37x37)
    [16, 4, 27, 0, 0],   // V6  (41x41)
    [18, 4, 31, 0, 0],   // V7  (45x45)
    [22, 2, 38, 2, 39],  // V8  (49x49)
    [22, 3, 36, 2, 37],  // V9  (53x53)
    [26, 4, 43, 1, 44],  // V10 (57x57)
    [30, 1, 50, 4, 51],  // V11 (61x61)
    [22, 6, 36, 2, 37],  // V12 (65x65)
    [22, 8, 37, 1, 38],  // V13 (69x69)
    [24, 4, 40, 5, 41],  // V14 (73x73)
    [24, 5, 41, 5, 42]   // V15 (77x77)
  ];

  const ALIGN_POS = [
    null,
    [],
    [6, 18],
    [6, 22],
    [6, 26],
    [6, 30],
    [6, 34],
    [6, 22, 38],
    [6, 24, 42],
    [6, 26, 46],
    [6, 28, 50],
    [6, 30, 54],
    [6, 32, 58],
    [6, 34, 62],
    [6, 26, 46, 66],
    [6, 26, 48, 70]
  ];

  // Format bits for EC Level M (indicator 00) and masks 0..7, pre-masked with 0x5412
  const FORMAT_BITS_M = [
    0x5412, 0x5125, 0x5e7c, 0x5b4b, 0x45f9, 0x40ce, 0x4f97, 0x4aa0
  ];

  // Version information bits for Versions 7..15
  const VERSION_BITS = {
    7: 0x07c94, 8: 0x085bc, 9: 0x09a99, 10: 0x0a4d3, 11: 0x0bbf6,
    12: 0x0c762, 13: 0x0d847, 14: 0x0e60d, 15: 0x0f928
  };

  function utf8Bytes(str) {
    if (typeof TextEncoder !== 'undefined') {
      return Array.from(new TextEncoder().encode(str));
    }
    const out = [];
    for (let i = 0; i < str.length; i++) {
      let c = str.charCodeAt(i);
      if (c < 0x80) out.push(c);
      else if (c < 0x800) out.push(0xc0 | (c >> 6), 0x80 | (c & 0x3f));
      else out.push(0xe0 | (c >> 12), 0x80 | ((c >> 6) & 0x3f), 0x80 | (c & 0x3f));
    }
    return out;
  }

  function chooseVersion(byteLen) {
    for (let v = 1; v < QR_M_SPECS.length; v++) {
      const s = QR_M_SPECS[v];
      const totalDataBytes = s[1] * s[2] + s[3] * s[4];
      const countBits = v <= 9 ? 8 : 16;
      const neededBits = 4 + countBits + byteLen * 8;
      if (neededBits <= totalDataBytes * 8) return v;
    }
    return -1;
  }

  function buildCodewords(bytes, version) {
    const s = QR_M_SPECS[version];
    const ecPerBlock = s[0], g1B = s[1], g1D = s[2], g2B = s[3], g2D = s[4];
    const totalDataBytes = g1B * g1D + g2B * g2D;
    const totalBits = totalDataBytes * 8;

    const bits = [];
    function pushBits(val, len) {
      for (let i = len - 1; i >= 0; i--) bits.push((val >> i) & 1);
    }

    pushBits(0x4, 4); // Byte mode
    pushBits(bytes.length, version <= 9 ? 8 : 16);
    for (let i = 0; i < bytes.length; i++) pushBits(bytes[i], 8);
    const term = Math.min(4, totalBits - bits.length);
    for (let i = 0; i < term; i++) bits.push(0);
    while (bits.length % 8 !== 0) bits.push(0);

    const data = [];
    for (let i = 0; i < bits.length; i += 8) {
      let b = 0;
      for (let j = 0; j < 8; j++) b = (b << 1) | bits[i + j];
      data.push(b);
    }
    const pads = [0xec, 0x11];
    for (let p = 0; data.length < totalDataBytes; p++) data.push(pads[p & 1]);

    const blocks = [];
    const ecs = [];
    let off = 0;
    for (let i = 0; i < g1B; i++) {
      const blk = data.slice(off, off + g1D);
      off += g1D;
      blocks.push(blk);
      ecs.push(rsCompute(blk, ecPerBlock));
    }
    for (let i = 0; i < g2B; i++) {
      const blk = data.slice(off, off + g2D);
      off += g2D;
      blocks.push(blk);
      ecs.push(rsCompute(blk, ecPerBlock));
    }

    const out = [];
    const maxData = Math.max(g1D, g2D);
    for (let i = 0; i < maxData; i++) {
      for (let b = 0; b < blocks.length; b++) {
        if (i < blocks[b].length) out.push(blocks[b][i]);
      }
    }
    for (let i = 0; i < ecPerBlock; i++) {
      for (let b = 0; b < ecs.length; b++) out.push(ecs[b][i]);
    }
    return out;
  }

  function makeMatrix(version, codewords) {
    const size = version * 4 + 17;
    const mod = Array.from({ length: size }, function () { return new Int8Array(size); });
    const fn = Array.from({ length: size }, function () { return new Uint8Array(size); });

    function setFn(r, c, dark) {
      if (r < 0 || c < 0 || r >= size || c >= size) return;
      mod[r][c] = dark ? 1 : 0;
      fn[r][c] = 1;
    }

    function drawFinder(top, left) {
      for (let dr = -1; dr <= 7; dr++) {
        for (let dc = -1; dc <= 7; dc++) {
          const r = top + dr, c = left + dc;
          if (r < 0 || c < 0 || r >= size || c >= size) continue;
          const inOuter = dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6;
          const onBorder = dr === 0 || dr === 6 || dc === 0 || dc === 6;
          const inCore = dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4;
          setFn(r, c, inOuter && (onBorder || inCore));
        }
      }
    }

    drawFinder(0, 0);
    drawFinder(0, size - 7);
    drawFinder(size - 7, 0);

    for (let i = 8; i < size - 8; i++) {
      if (!fn[6][i]) setFn(6, i, i % 2 === 0);
      if (!fn[i][6]) setFn(i, 6, i % 2 === 0);
    }

    const align = ALIGN_POS[version] || [];
    for (let i = 0; i < align.length; i++) {
      for (let j = 0; j < align.length; j++) {
        const ar = align[i], ac = align[j];
        if (fn[ar][ac]) continue;
        for (let dr = -2; dr <= 2; dr++) {
          for (let dc = -2; dc <= 2; dc++) {
            const dist = Math.max(Math.abs(dr), Math.abs(dc));
            setFn(ar + dr, ac + dc, dist === 2 || dist === 0);
          }
        }
      }
    }

    // Reserve format areas + dark module
    for (let i = 0; i < 9; i++) {
      if (i !== 6) {
        setFn(8, i, false);
        setFn(i, 8, false);
      }
    }
    for (let i = 0; i < 8; i++) {
      setFn(8, size - 1 - i, false);
      setFn(size - 1 - i, 8, false);
    }
    setFn(size - 8, 8, true);

    // Version info for >= 7
    if (version >= 7 && VERSION_BITS[version]) {
      const vb = VERSION_BITS[version];
      for (let i = 0; i < 18; i++) {
        const bit = ((vb >> i) & 1) === 1;
        const r = Math.floor(i / 3);
        const c = size - 11 + (i % 3);
        setFn(r, c, bit);
        setFn(c, r, bit);
      }
    }

    // Place data bits in upward/downward 2-column zig-zag
    let bitIdx = 0;
    const totalDataBits = codewords.length * 8;
    let upward = true;
    for (let col = size - 1; col >= 1; col -= 2) {
      if (col === 6) col--;
      for (let step = 0; step < size; step++) {
        const r = upward ? (size - 1 - step) : step;
        for (let dc = 0; dc < 2; dc++) {
          const c = col - dc;
          if (fn[r][c]) continue;
          let dark = false;
          if (bitIdx < totalDataBits) {
            dark = ((codewords[bitIdx >> 3] >> (7 - (bitIdx & 7))) & 1) === 1;
            bitIdx++;
          }
          mod[r][c] = dark ? 1 : 0;
        }
      }
      upward = !upward;
    }

    function applyFormat(grid, mask) {
      const fb = FORMAT_BITS_M[mask];
      for (let i = 0; i < 6; i++) grid[8][i] = (fb >> (14 - i)) & 1;
      grid[8][7] = (fb >> 8) & 1;
      grid[8][8] = (fb >> 7) & 1;
      grid[7][8] = (fb >> 6) & 1;
      for (let i = 0; i < 6; i++) grid[5 - i][8] = (fb >> (5 - i)) & 1;
      for (let i = 0; i < 8; i++) grid[8][size - 1 - i] = (fb >> i) & 1;
      for (let i = 0; i < 7; i++) grid[size - 1 - i][8] = (fb >> (14 - i)) & 1;
    }

    function maskBit(mask, r, c) {
      switch (mask) {
        case 0: return (r + c) % 2 === 0;
        case 1: return r % 2 === 0;
        case 2: return c % 3 === 0;
        case 3: return (r + c) % 3 === 0;
        case 4: return (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0;
        case 5: return ((r * c) % 2) + ((r * c) % 3) === 0;
        case 6: return (((r * c) % 2) + ((r * c) % 3)) % 2 === 0;
        default: return (((r + c) % 2) + ((r * c) % 3)) % 2 === 0;
      }
    }

    function penalty(grid) {
      let score = 0;
      for (let r = 0; r < size; r++) {
        let run = 1;
        for (let c = 1; c < size; c++) {
          if (grid[r][c] === grid[r][c - 1]) {
            run++;
            if (run === 5) score += 3;
            else if (run > 5) score += 1;
          } else run = 1;
        }
      }
      for (let c = 0; c < size; c++) {
        let run = 1;
        for (let r = 1; r < size; r++) {
          if (grid[r][c] === grid[r - 1][c]) {
            run++;
            if (run === 5) score += 3;
            else if (run > 5) score += 1;
          } else run = 1;
        }
      }
      for (let r = 0; r < size - 1; r++) {
        for (let c = 0; c < size - 1; c++) {
          const v = grid[r][c];
          if (v === grid[r][c + 1] && v === grid[r + 1][c] && v === grid[r + 1][c + 1]) score += 3;
        }
      }
      let darkCount = 0;
      for (let r = 0; r < size; r++) {
        for (let c = 0; c < size; c++) if (grid[r][c]) darkCount++;
      }
      const pct = (darkCount * 100) / (size * size);
      score += Math.floor(Math.abs(pct - 50) / 5) * 10;
      return score;
    }

    let bestGrid = null;
    let bestScore = Infinity;
    for (let mask = 0; mask < 8; mask++) {
      const g = mod.map(function (row, r) {
        const copy = new Int8Array(row);
        for (let c = 0; c < size; c++) {
          if (!fn[r][c] && maskBit(mask, r, c)) copy[c] ^= 1;
        }
        return copy;
      });
      applyFormat(g, mask);
      const sc = penalty(g);
      if (sc < bestScore) {
        bestScore = sc;
        bestGrid = g;
      }
    }
    return bestGrid;
  }

  function encodeMatrix(text) {
    const bytes = utf8Bytes(String(text || ''));
    const v = chooseVersion(bytes.length);
    if (v < 0) return null;
    const cw = buildCodewords(bytes, v);
    return makeMatrix(v, cw);
  }

  function renderQRSVG(text, pixelSize) {
    const matrix = encodeMatrix(text);
    if (!matrix) return null;
    const quiet = 3;
    const size = matrix.length;
    const total = size + quiet * 2;
    const px = pixelSize || 200;

    const svg = document.createElementNS(SVG_NS, 'svg');
    svg.setAttribute('width', String(px));
    svg.setAttribute('height', String(px));
    svg.setAttribute('viewBox', '0 0 ' + total + ' ' + total);
    svg.setAttribute('shape-rendering', 'crispEdges');
    svg.setAttribute('role', 'img');
    svg.setAttribute('aria-label', '房间邀请二维码');

    const bg = document.createElementNS(SVG_NS, 'rect');
    bg.setAttribute('width', String(total));
    bg.setAttribute('height', String(total));
    bg.setAttribute('fill', '#ffffff');
    svg.appendChild(bg);

    let d = '';
    for (let r = 0; r < size; r++) {
      for (let c = 0; c < size; c++) {
        if (matrix[r][c]) {
          d += 'M' + (c + quiet) + ',' + (r + quiet) + 'h1v1h-1z';
        }
      }
    }
    const path = document.createElementNS(SVG_NS, 'path');
    path.setAttribute('d', d);
    path.setAttribute('fill', '#0f172a');
    svg.appendChild(path);
    return svg;
  }

  window.LPIcons = {
    create: createIcon,
    setButton: setButtonIconLabel
  };
  window.LPSound = LPSound;
  window.LPQRCode = {
    encodeMatrix: encodeMatrix,
    renderSVG: renderQRSVG
  };
})();
