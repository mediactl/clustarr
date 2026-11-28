// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later.
//
// Metrics probe for the typography / spacing / control-sizing audit.
// For every page at desktop, tablet and phone, records the computed type,
// box and colour metrics of each visible UI element by kind, then groups
// identical signatures so inconsistencies show as several signatures for one
// kind. Read-only: it never clicks anything.
// usage: BASE=http://host:port node hack/ui-metrics/metrics.js <outdir> [page-regex]
// PAGES names items of the library it was written against; edit them for another.
const { chromium } = require('playwright-core');
const fs = require('fs');
const path = require('path');

const BASE = process.env.BASE || 'http://127.0.0.1:8110';
const NS = '/library/clustarr-system';
const PAGES = [
  ['dashboard', '/dashboard'], ['library-root', '/library'], ['library-movies', '/library/movies'],
  ['library-music', '/library/music'], ['collections', '/library/collections'], ['hubs', '/library/hubs'],
  ['add-movie', '/library/movies/add?q=alien'], ['movie', NS + '/movie/dune-part-two-d205c09a90'],
  ['series', NS + '/series/severance-ade446c21c'], ['season', NS + '/series/severance-ade446c21c/seasons/1'],
  ['episode', NS + '/episode/severance-ade446c21c-s01e01'], ['artist', NS + '/artist/21-savage-0f9d3ee5ef'],
  ['album', NS + '/album/21-savage-0f9d3ee5ef-b28543b8'], ['author', NS + '/author/j.r.r-tolkien-888d9847ae'],
  ['book', NS + '/book/j.r.r-tolkien-888d9847ae-d5adda91'], ['activity-downloads', '/activity/downloads'],
  ['activity-transcodes', '/activity/transcodes'], ['activity-subtitles', '/activity/subtitles'],
  ['livetv-channels', '/livetv/channels'], ['livetv-guide', '/livetv/guide'], ['livetv-sources', '/livetv/sources'],
  ['settings', '/settings'], ['settings-category', '/settings/indexers'],
  ['settings-edit', '/settings#modal=/settings/edit/indexers/clustarr-system/amenzb'],
  ['unmatched', '/unmatched'], ['import-lists', '/import-lists'],
];
const DEVICES = {
  desktop: { viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1 },
  tablet: { viewport: { width: 820, height: 1180 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true,
    userAgent: 'Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1' },
  phone: { viewport: { width: 390, height: 844 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true,
    userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1' },
};

// What is measured, by kind. A text kind records type; a control kind its box.
const KINDS = {
  'large-title': 'h1',
  'section-header': 'h2, [data-section-header], [data-group-header], h3',
  'row-title': '[data-slot="item-title"], [data-row-title], [data-slot="card-title"], [data-add-title]',
  'row-secondary': '[data-slot="item-description"], [data-row-sub], [data-slot="card-description"], [data-add-meta], [data-source-line]',
  'label': '[data-slot="field-label"], label, dt',
  'body-text': 'p, dd',
  'button': '[data-slot="button"], .group\\/button, [data-slot="dropdown-menu-trigger"], [data-slot="popover-trigger"]',
  'input': 'input:not([type=hidden]):not([type=checkbox]):not([type=radio]), textarea, [data-slot="select-trigger"], select',
  'switch': '[data-slot="switch"]',
  'checkbox': '[data-slot="checkbox"]',
  'badge': '[data-slot="badge"]',
  'segment': '[data-slot="tabs-trigger"]',
  'segment-list': '[data-slot="tabs-list"]',
  'icon-in-control': '[data-slot="button"] svg, .group\\/button svg, [data-slot="tabs-trigger"] svg, [data-slot="dropdown-menu-item"] svg',
  'icon-tile': '[data-icon-tile]',
  'menu-item': '[data-slot="dropdown-menu-item"]',
  'list-row': '[data-grouped] > [data-slot="item"], [data-slot="table-row"], tr',
  'nav-item': '[data-slot="sidebar-menu-button"], [data-tabbar] nav a',
  'platter': '[data-slot="card"], [data-grouped], .panel',
};
const TEXT_KINDS = new Set(['large-title', 'section-header', 'row-title', 'row-secondary', 'label', 'body-text', 'badge', 'segment', 'menu-item', 'nav-item']);

(async () => {
  const out = process.argv[2];
  const filter = process.argv[3] ? new RegExp(process.argv[3]) : null;
  fs.mkdirSync(out, { recursive: true });
  const browser = await chromium.launch({ executablePath: '/usr/bin/chromium', args: ['--hide-scrollbars'] });
  const groups = {}; // kind -> signature -> {n, where:Set, example}
  for (const [dev, d] of Object.entries(DEVICES)) {
    const ctx = await browser.newContext({ ...d, colorScheme: 'dark' });
    const page = await ctx.newPage();
    for (const [name, url] of PAGES) {
      if (filter && !filter.test(name)) continue;
      try {
        await page.goto(BASE + url, { waitUntil: 'domcontentloaded', timeout: 30000 });
        await page.waitForTimeout(name === 'add-movie' ? 5000 : 2200);
        const rows = await page.evaluate(([KINDS, TEXT]) => {
          const textKinds = new Set(TEXT);
          const out = [];
          const px = (v) => (v === 'normal' ? v : Math.round(parseFloat(v) * 10) / 10);
          const desc = (el) => {
            const bits = [el.tagName.toLowerCase()];
            for (const a of el.getAttributeNames()) {
              if (a.startsWith('data-') && !a.startsWith('data-templ') && bits.length < 4) bits.push('[' + a + ']');
            }
            const t = (el.innerText || el.getAttribute('aria-label') || '').trim().replace(/\s+/g, ' ').slice(0, 28);
            return bits.join('') + (t ? ' "' + t + '"' : '');
          };
          for (const [kind, sel] of Object.entries(KINDS)) {
            const seen = new Set();
            document.querySelectorAll(sel).forEach((el) => {
              if (seen.has(el)) return;
              seen.add(el);
              const r = el.getBoundingClientRect();
              if (r.width < 1 || r.height < 1) return;
              const cs = getComputedStyle(el);
              if (cs.visibility === 'hidden' || cs.display === 'none' || parseFloat(cs.opacity) === 0) return;
              let sig;
              if (textKinds.has(kind) || kind === 'button' || kind === 'input') {
                sig = {
                  fs: px(cs.fontSize), lh: px(cs.lineHeight), fw: cs.fontWeight, ls: cs.letterSpacing,
                };
              } else sig = {};
              if (!textKinds.has(kind) || kind === 'badge' || kind === 'segment' || kind === 'menu-item' || kind === 'nav-item') {
                sig.h = Math.round(r.height);
                if (['switch', 'checkbox', 'icon-in-control', 'icon-tile'].includes(kind) || r.width < 48) sig.w = Math.round(r.width);
                sig.pad = [cs.paddingTop, cs.paddingRight, cs.paddingBottom, cs.paddingLeft].map(px).join(' ');
                sig.radius = cs.borderTopLeftRadius;
              }
              if (kind === 'button' || kind === 'segment-list' || kind === 'list-row') sig.gap = cs.columnGap;
              if (kind === 'icon-in-control') sig.stroke = cs.strokeWidth;
              if (textKinds.has(kind)) sig.color = cs.color;
              out.push({ kind, sig: JSON.stringify(sig), ex: desc(el) });
            });
          }
          return out;
        }, [KINDS, [...TEXT_KINDS]]);
        for (const r of rows) {
          const g = (groups[r.kind] = groups[r.kind] || {});
          const e = (g[r.sig] = g[r.sig] || { n: 0, where: new Set(), examples: new Set() });
          e.n++;
          e.where.add(name + '@' + dev);
          if (e.examples.size < 3) e.examples.add(r.ex);
        }
        console.log(name, dev, rows.length);
      } catch (e) {
        console.error(name, dev, e.message);
      }
    }
    await ctx.close();
  }
  await browser.close();
  // Write the grouped signatures, most frequent first, per kind.
  const json = {};
  let md = '# UI metrics probe\n\nPer kind, each distinct computed signature with its count, where it occurs (page@device) and up to three examples. Several signatures for one kind are the inconsistencies.\n\n';
  for (const [kind, g] of Object.entries(groups)) {
    const list = Object.entries(g).map(([sig, e]) => ({ sig: JSON.parse(sig), n: e.n, where: [...e.where], examples: [...e.examples] }))
      .sort((a, b) => b.n - a.n);
    json[kind] = list;
    md += `## ${kind} (${list.length} signatures)\n\n`;
    for (const s of list.slice(0, 40)) {
      const where = s.where.length > 6 ? s.where.slice(0, 6).join(', ') + ` … +${s.where.length - 6}` : s.where.join(', ');
      md += `- **${s.n}×** \`${JSON.stringify(s.sig)}\`\n  - where: ${where}\n  - e.g. ${s.examples.join(' | ')}\n`;
    }
    if (list.length > 40) md += `- … ${list.length - 40} rarer signatures in metrics.json\n`;
    md += '\n';
  }
  fs.writeFileSync(path.join(out, 'metrics.json'), JSON.stringify(json, null, 1));
  fs.writeFileSync(path.join(out, 'metrics.md'), md);
  console.log('wrote', path.join(out, 'metrics.md'));
})();
