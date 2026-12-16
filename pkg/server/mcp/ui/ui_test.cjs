const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const a11y = require('./a11y.js');
const md = require('./markdown.js');
const app = require('./app.js');
const graph = require('./graph.js');

test('markdown: empty headings and footnotes terminate without infinite loop', () => {
  const emptyHeadingOut = md.render('# \n##\t\n###   \n#hashtag');
  assert.match(emptyHeadingOut, /<h1><\/h1>/);
  assert.match(emptyHeadingOut, /<h2><\/h2>/);
  assert.match(emptyHeadingOut, /<h3><\/h3>/);
  assert.match(emptyHeadingOut, /<p>#hashtag<\/p>/);

  const emptyFootnoteOut = md.render('Text[^1]\n\n[^1]:\n[^2]:   \n[^3]:\n  continued text');
  assert.match(emptyFootnoteOut, /id="fn-1"/);
  assert.match(emptyFootnoteOut, /id="fn-2"/);
  assert.match(emptyFootnoteOut, /id="fn-3".*continued text/);
});

test('markdown: underscores inside links, footnotes, and snake_case are not mangled', () => {
  const html = md.render(
    'See [Users](tables/user_events.md) and [Orders](tables/order_items.md) for daily_active and GEMINI_API_KEY [^my_source].\n\n[^my_source]: doc_ref'
  );
  assert.match(html, /data-okf-href="tables\/user_events\.md"/);
  assert.match(html, /data-okf-href="tables\/order_items\.md"/);
  assert.match(html, /daily_active/);
  assert.match(html, /GEMINI_API_KEY/);
  assert.match(html, /data-fn="my_source"/);
  assert.doesNotMatch(html, /<em>events/);
  assert.doesNotMatch(html, /<em>API<\/em>/);

  const emHtml = md.render('This is _italic_ and __bold__ text.');
  assert.match(emHtml, /<em>italic<\/em>/);
  assert.match(emHtml, /<strong>bold<\/strong>/);
});

test('markdown: quoted link titles, images, unsafe hrefs, and nested/indented fences', () => {
  const linkOut = md.render('[Users](tables/users.md "Users & Roles Table")');
  assert.match(linkOut, /<a href="#" class="okf-link" data-okf-href="tables\/users\.md">Users<\/a>/);

  const imgHttpOut = md.render('![See `foo`](https://example.com/arch.png "Arch & Flow")');
  assert.match(imgHttpOut, /^<p><a href="#" class="okf-link" data-okf-href="https:\/\/example\.com\/arch\.png">\[Image: See <code>foo<\/code>\]<\/a><\/p>$/);

  const imgLocalOut = md.render('![Local](assets/local.png)');
  assert.match(imgLocalOut, /<span class="muted-note">\[Image: Local\]<\/span>/);
  assert.doesNotMatch(imgLocalOut, /!<a/);

  const xssOut = md.render('[Click](javascript:alert(1)) [Img](data:text/html,hi) [VB](vbscript:msgbox(1))');
  assert.doesNotMatch(xssOut, /okf-link/);
  assert.match(xssOut, /Click/);

  const fenceOut = md.render('```markdown\n    ```sql\nSELECT 1;\n    ```\n```');
  assert.equal((fenceOut.match(/<pre>/g) || []).length, 1);
  assert.match(fenceOut, /SELECT 1;/);

  const fourBacktickOut = md.render('````markdown\n```sql\nSELECT 2;\n```\n````');
  assert.equal((fourBacktickOut.match(/<pre>/g) || []).length, 1);
  assert.match(fourBacktickOut, /SELECT 2;/);
});

test('markdown: stripFrontmatter and idPrefix options', () => {
  const skillDoc = '---\nname: test-skill\ndescription: demo_skill\n---\n\n# Heading\n\nRef[^1]\n\n[^1]: Note';
  const out = md.render(skillDoc, { stripFrontmatter: true, idPrefix: 'skill-' });
  assert.doesNotMatch(out, /test-skill/);
  assert.match(out, /<h1>Heading<\/h1>/);
  assert.match(out, /href="#skill-fn-1"/);
  assert.match(out, /id="skill-fn-1"/);
});

test('app helpers: resolveConceptId sibling-first and prototype safety', () => {
  const map = {
    'users': { id: 'users' },
    'tables/users': { id: 'tables/users' },
    'tables/orders': { id: 'tables/orders' },
    'metrics/mrr': { id: 'metrics/mrr' },
  };
  assert.equal(app.resolveConceptId('users', 'tables/orders', map), 'tables/users');
  assert.equal(app.resolveConceptId('../metrics/mrr', 'tables/orders', map), 'metrics/mrr');
  assert.equal(app.resolveConceptId('/users', 'tables/orders', map), 'users');
  assert.equal(app.resolveConceptId('toString', '', map), null);
  assert.equal(app.resolveConceptId('constructor', 'tables/orders', map), null);
});

test('app helpers: stripHrefForConcept handles okf://, query, encoding, and hashes', () => {
  assert.equal(app.stripHrefForConcept('okf://concept/tables/users.md?tab=1#schema'), 'tables/users');
  assert.equal(app.stripHrefForConcept('tables/my%20table.md?foo=bar#sec'), 'tables/my table');
});

test('app helpers: highlight only declared query parameters and escape query text', () => {
  const highlighted = app.highlightQueryParameters(
    'SELECT @as_of_date, @undeclared FROM users WHERE note = "<unsafe>";',
    [{ name: 'as_of_date' }]
  );
  assert.equal(
    highlighted,
    'SELECT <span class="query-param">@as_of_date</span>, @undeclared FROM users WHERE note = &quot;&lt;unsafe&gt;&quot;;'
  );
});

test('app helpers: normalizeConcept only extracts # Computation for attestation types', () => {
  const playbook = app.normalizeConcept({
    id: 'playbooks/deploy',
    frontmatter: { type: 'Playbook', title: 'Deploy' },
    body: '# Computation\n```sql\nSELECT 1;\n```\n',
  });
  assert.equal(playbook.sanctionedQuery, '');

  const att = app.normalizeConcept({
    id: 'computations/mrr',
    frontmatter: { type: 'Attested Computation', title: 'MRR' },
    body: '# Computation\n```sql\nSELECT 42;\n```\n',
  });
  assert.equal(att.sanctionedQuery, 'SELECT 42;');
});

test('app helpers: deriveTrustTier precedence and timestamps', () => {
  assert.equal(app.deriveTrustTier({ verified: [{ by: 'human:alice', at: '2026-02-01T00:00:00Z' }], generated: { at: '2026-01-01T00:00:00Z' } }), 'human-reviewed');
  assert.equal(app.deriveTrustTier({ verified: [{ by: 'process:ci', at: '2026-02-01T00:00:00Z' }], generated: { at: '2026-01-01T00:00:00Z' } }), 'machine-confirmed');
  assert.equal(app.deriveTrustTier({ verified: [{ by: 'human:alice', at: '2025-01-01T00:00:00Z' }], generated: { at: '2026-01-01T00:00:00Z' } }), 'unverified');
});

test('app helpers: isOfflineQAResult reads structured offline flag', () => {
  assert.equal(app.isOfflineQAResult({ offline: true, answer: 'summary' }), true);
  assert.equal(app.isOfflineQAResult({ offline: false, answer: 'summary' }), false);
  assert.equal(app.isOfflineQAResult({ answer: 'summary' }), false);
  assert.equal(app.isOfflineQAResult(null), false);
});

test('graph: typeColor uses word boundaries so stable reference is not matched as table', () => {
  assert.equal(graph.typeColor('stable reference'), '#047857');
  assert.equal(graph.typeColor('BigQuery Table'), '#1d4ed8');
  assert.equal(graph.typeColor('Attested Computation'), '#be185d');
  assert.equal(graph.typeColor('Unknown Kind'), '#475569');
});

test('bridge: CSS variable guard, theme override clear, request timeout, and teardown', async () => {
  const setProps = {};
  const removedProps = [];
  const listeners = {};
  const posted = [];
  const classSet = new Set();

  const origDoc = global.document;
  const origWin = global.window;
  const origParent = global.parent;
  const origAdd = global.addEventListener;
  const origRemove = global.removeEventListener;

  try {
    global.document = {
      documentElement: {
        classList: {
          toggle: (cls, force) => {
            if (force) classSet.add(cls);
            else classSet.delete(cls);
          },
          contains: (cls) => classSet.has(cls),
        },
        style: {
          setProperty: (k, v) => { setProps[k] = v; },
          removeProperty: (k) => { removedProps.push(k); delete setProps[k]; },
        },
      },
      body: { style: {} },
    };

    const parentMock = {
      postMessage: (msg) => {
        posted.push(msg);
        if (msg.method === 'ui/initialize') {
          setImmediate(() => {
            listeners.message({
              source: parentMock,
              data: {
                jsonrpc: '2.0',
                id: msg.id,
                result: {
                  hostCapabilities: { serverTools: {} },
                  hostContext: {
                    theme: 'dark',
                    containerDimensions: { maxHeight: 400 },
                    styles: {
                      variables: {
                        '--color-background-primary': '#111111',
                        'invalidKey': 'red',
                      },
                    },
                  },
                },
              },
            });
          });
        }
      },
    };
    global.parent = parentMock;
    global.addEventListener = (ev, fn) => { listeners[ev] = fn; };
    global.removeEventListener = (ev, fn) => {
      if (listeners[ev] === fn) delete listeners[ev];
    };

    delete require.cache[require.resolve('./bridge.js')];
    const bridge = require('./bridge.js');
    bridge.setRequestTimeoutMs(40);

    await bridge.connect();
    assert.equal(bridge.isConnected(), true);
    assert.equal(setProps['--color-background-primary'], '#111111');
    assert.equal(setProps['invalidKey'], undefined);
    assert.equal(global.document.body.style.minHeight, '0px');

    bridge.clearHostThemeOverrides();
    assert.ok(removedProps.includes('--color-background-primary'));
    assert.equal(setProps['--color-background-primary'], undefined);

    // 4 timed-out tool calls must NOT deadlock the 5th tool call
    const timeouts = [1, 2, 3, 4].map((n) =>
      bridge.callTool('slow_' + n, {}).catch((e) => e.message)
    );
    const results = await Promise.all(timeouts);
    for (const msg of results) {
      assert.match(msg, /timed out/);
    }

    // Respond to the 5th call normally
    parentMock.postMessage = (msg) => {
      posted.push(msg);
      if (msg.method === 'tools/call') {
        setImmediate(() => {
          listeners.message({
            source: parentMock,
            data: { jsonrpc: '2.0', id: msg.id, result: { content: [{ type: 'text', text: 'ok' }] } },
          });
        });
      }
    };
    const okRes = await bridge.callTool('fast_tool', {});
    assert.equal(okRes.content[0].text, 'ok');

    // Teardown rejects pending call and removes message listener
    parentMock.postMessage = (msg) => { posted.push(msg); };
    const pendingCall = bridge.callTool('pending_before_teardown', {});
    listeners.message({
      source: parentMock,
      data: { jsonrpc: '2.0', id: 999, method: 'ui/resource-teardown', params: {} },
    });
    await assert.rejects(pendingCall, /torn down/);
    assert.equal(bridge.isConnected(), false);
    assert.equal(listeners.message, undefined);
    await assert.rejects(bridge.callTool('after_teardown', {}), /torn down/);
  } finally {
    global.document = origDoc;
    global.window = origWin;
    global.parent = origParent;
    global.addEventListener = origAdd;
    global.removeEventListener = origRemove;
  }
});

function createMockElement(initialAttrs = {}) {
  const attrs = Object.assign({}, initialAttrs);
  const classes = new Set();
  const listeners = {};
  return {
    id: attrs.id || '',
    hidden: false,
    textContent: '',
    innerHTML: '',
    style: {},
    classList: {
      toggle: (cls, force) => {
        const shouldAdd = force === undefined ? !classes.has(cls) : Boolean(force);
        if (shouldAdd) classes.add(cls);
        else classes.delete(cls);
        return shouldAdd;
      },
      contains: (cls) => classes.has(cls),
    },
    setAttribute: (k, v) => {
      attrs[k] = String(v);
      if (k === 'id') this.id = String(v);
    },
    getAttribute: (k) => (Object.prototype.hasOwnProperty.call(attrs, k) ? attrs[k] : null),
    removeAttribute: (k) => { delete attrs[k]; },
    addEventListener: (ev, fn) => {
      if (!listeners[ev]) listeners[ev] = [];
      listeners[ev].push(fn);
    },
    removeEventListener: (ev, fn) => {
      if (!listeners[ev]) return;
      listeners[ev] = listeners[ev].filter((f) => f !== fn);
    },
    dispatch: (ev, payload) => {
      (listeners[ev] || []).forEach((fn) => fn(payload || {}));
    },
    getBoundingClientRect: () => ({ left: 100, top: 80, width: 40, height: 40, bottom: 120, right: 140 }),
  };
}

test('a11y: syncPressedState and setSegmentedGroupValue keep aria-pressed and .active in sync', () => {
  const btnA = createMockElement({ 'data-dir': 'outbound' });
  const btnB = createMockElement({ 'data-dir': 'inbound' });
  const btnC = createMockElement({ 'data-dir': 'bidirectional' });

  assert.equal(a11y.syncPressedState(btnA, true), true);
  assert.equal(btnA.getAttribute('aria-pressed'), 'true');
  assert.equal(btnA.classList.contains('active'), true);

  assert.equal(a11y.syncPressedState(btnA, false), false);
  assert.equal(btnA.getAttribute('aria-pressed'), 'false');
  assert.equal(btnA.classList.contains('active'), false);

  const group = {
    querySelectorAll: (sel) => (sel === '.seg-btn' ? [btnA, btnB, btnC] : []),
  };
  a11y.setSegmentedGroupValue(group, 'data-dir', 'inbound');
  assert.equal(btnA.getAttribute('aria-pressed'), 'false');
  assert.equal(btnA.classList.contains('active'), false);
  assert.equal(btnB.getAttribute('aria-pressed'), 'true');
  assert.equal(btnB.classList.contains('active'), true);
  assert.equal(btnC.getAttribute('aria-pressed'), 'false');
  assert.equal(btnC.classList.contains('active'), false);
});

test('a11y: announceLive sets live-region attributes and uses clear-then-set cycle', async () => {
  const statusEl = createMockElement();
  statusEl.textContent = '3 concepts';

  a11y.announceLive(statusEl, '3 concepts', { role: 'status', politeness: 'polite', delay: 5 });
  assert.equal(statusEl.getAttribute('role'), 'status');
  assert.equal(statusEl.getAttribute('aria-live'), 'polite');
  assert.equal(statusEl.getAttribute('aria-atomic'), 'true');
  // Cleared synchronously before re-applying so repeated messages announce.
  assert.equal(statusEl.textContent, '');

  await new Promise((resolve) => setTimeout(resolve, 20));
  assert.equal(statusEl.textContent, '3 concepts');

  const alertEl = createMockElement();
  a11y.announceLive(alertEl, 'Export failed', { role: 'alert', politeness: 'assertive', sync: true });
  assert.equal(alertEl.getAttribute('role'), 'alert');
  assert.equal(alertEl.getAttribute('aria-live'), 'assertive');
  assert.equal(alertEl.textContent, 'Export failed');

  const htmlEl = createMockElement();
  a11y.announceLive(htmlEl, 'Valid', { html: '<span>Valid</span>', sync: true });
  assert.equal(htmlEl.innerHTML, '<span>Valid</span>');
});

test('a11y: createAccessibleTooltip supports focus, hover-bridge persistence, and Escape dismissal', async () => {
  const docListeners = {};
  const origDoc = global.document;
  try {
    global.document = {
      addEventListener: (ev, fn) => {
        if (!docListeners[ev]) docListeners[ev] = [];
        docListeners[ev].push(fn);
      },
      removeEventListener: (ev, fn) => {
        if (!docListeners[ev]) return;
        docListeners[ev] = docListeners[ev].filter((f) => f !== fn);
      },
    };

    const tooltipEl = createMockElement({ id: 'graph-tooltip' });
    tooltipEl.hidden = true;
    const containerEl = {
      getBoundingClientRect: () => ({ left: 0, top: 0, width: 640, height: 480 }),
    };
    const triggerEl = createMockElement({ 'aria-describedby': 'existing-hint' });

    const ctrl = a11y.createAccessibleTooltip(tooltipEl, containerEl, { hideDelayMs: 15 });
    assert.equal(tooltipEl.getAttribute('role'), 'tooltip');

    ctrl.bindTrigger(triggerEl, () => '<strong>Users</strong>');

    // Focus opens tooltip using anchor-rect fallback and preserves existing aria-describedby tokens.
    triggerEl.dispatch('focus');
    assert.equal(ctrl.isOpen(), true);
    assert.equal(tooltipEl.hidden, false);
    assert.equal(tooltipEl.innerHTML, '<strong>Users</strong>');
    assert.equal(triggerEl.getAttribute('aria-describedby'), 'existing-hint graph-tooltip');
    assert.equal(tooltipEl.style.left, '128px');
    assert.equal(tooltipEl.style.top, '128px');

    // Pressing Escape closes tooltip without moving focus and cleans up aria-describedby.
    let blurCalled = false;
    triggerEl.blur = () => { blurCalled = true; };
    (docListeners.keydown || []).forEach((fn) => fn({ key: 'Escape' }));
    assert.equal(ctrl.isOpen(), false);
    assert.equal(tooltipEl.hidden, true);
    assert.equal(triggerEl.getAttribute('aria-describedby'), 'existing-hint');
    assert.equal(blurCalled, false);

    // Mouseenter opens with pointer coordinates; moving onto tooltip keeps it open.
    triggerEl.dispatch('mouseenter', { clientX: 200, clientY: 150 });
    assert.equal(ctrl.isOpen(), true);
    assert.equal(tooltipEl.style.left, '212px');
    assert.equal(tooltipEl.style.top, '162px');

    triggerEl.dispatch('mouseleave');
    tooltipEl.dispatch('mouseenter');
    await new Promise((resolve) => setTimeout(resolve, 30));
    assert.equal(ctrl.isOpen(), true);

    // Leaving tooltip closes it after the hover-bridge delay.
    tooltipEl.dispatch('mouseleave');
    await new Promise((resolve) => setTimeout(resolve, 30));
    assert.equal(ctrl.isOpen(), false);
    assert.equal(tooltipEl.hidden, true);

    ctrl.destroy();
    assert.equal((docListeners.keydown || []).length, 0);
  } finally {
    global.document = origDoc;
  }
});

test('index.html: static DOM/ARIA assertions for labels, segmented groups, live regions, and tooltip', () => {
  const html = fs.readFileSync(path.join(__dirname, 'index.html'), 'utf8');

  // Verify {{A11Y_JS}} is embedded before {{GRAPH_JS}} and {{APP_JS}}.
  const a11yPos = html.indexOf('{{A11Y_JS}}');
  const graphPos = html.indexOf('{{GRAPH_JS}}');
  const appPos = html.indexOf('{{APP_JS}}');
  assert.ok(a11yPos > 0 && a11yPos < graphPos && a11yPos < appPos, '{{A11Y_JS}} must precede graph.js and app.js');

  // Collect all element IDs and explicit <label for="..."> targets.
  const allIds = new Set();
  for (const m of html.matchAll(/\bid="([^"]+)"/g)) {
    allIds.add(m[1]);
  }
  const labelForIds = new Set();
  for (const m of html.matchAll(/<label\b[^>]*\bfor="([^"]+)"/g)) {
    labelForIds.add(m[1]);
  }

  // Every input, select, and textarea must have an accessible label.
  const controlRe = /<(input|select|textarea)\b([^>]*)>/gi;
  let controlCount = 0;
  for (const m of html.matchAll(controlRe)) {
    controlCount++;
    const tag = m[1].toLowerCase();
    const attrs = m[2];
    const idMatch = attrs.match(/\bid="([^"]+)"/);
    const id = idMatch ? idMatch[1] : '';
    const hasAriaLabel = /\baria-label="[^"]+"/i.test(attrs);
    const ariaLabelledByMatch = attrs.match(/\baria-labelledby="([^"]+)"/i);
    const hasValidLabelledBy = Boolean(
      ariaLabelledByMatch &&
      ariaLabelledByMatch[1].trim().split(/\s+/).every((refId) => allIds.has(refId))
    );
    const hasForLabel = Boolean(id && labelForIds.has(id));
    // Check if wrapped directly inside a <label ...>...</label> (e.g., checkbox rows).
    const beforeControl = html.slice(Math.max(0, m.index - 200), m.index);
    const lastOpenLabel = beforeControl.lastIndexOf('<label');
    const lastCloseLabel = beforeControl.lastIndexOf('</label>');
    const wrappedInLabel = lastOpenLabel !== -1 && lastOpenLabel > lastCloseLabel;

    assert.ok(
      hasAriaLabel || hasValidLabelledBy || hasForLabel || wrappedInLabel,
      `Control <${tag}${id ? ' id="' + id + '"' : ''}> is missing an accessible label`
    );
  }
  assert.ok(controlCount >= 14, `Expected at least 14 form controls, found ${controlCount}`);

  // Every segmented group must have role="group", accessible name, and aria-pressed on .seg-btn buttons.
  for (const groupId of ['asm-direction-group', 'asm-encoding-group', 'asm-format-group', 'skill-mode-group']) {
    const groupRe = new RegExp(`<div\\b([^>]*id="${groupId}"[^>]*)>([\\s\\S]*?)<\\/div>`);
    const gm = html.match(groupRe);
    assert.ok(gm, `Missing segmented group #${groupId}`);
    assert.match(gm[1], /\brole="group"/, `#${groupId} must have role="group"`);
    assert.match(gm[1], /\b(aria-label|aria-labelledby)="[^"]+"/, `#${groupId} must have an accessible name`);
    const btns = [...gm[2].matchAll(/<button\b([^>]*)>/g)];
    assert.ok(btns.length >= 2, `#${groupId} must contain segmented buttons`);
    for (const b of btns) {
      assert.match(b[1], /\baria-pressed="(true|false)"/, `Button in #${groupId} must have aria-pressed`);
    }
  }

  // Every status/error banner must have a live-region role and aria-live.
  const liveRegions = [
    { id: 'pending-badge', role: 'status', live: 'polite' },
    { id: 'toast-banner', role: 'status', live: 'polite' },
    { id: 'exp-count', role: 'status', live: 'polite' },
    { id: 'skill-error-banner', role: 'alert', live: 'assertive' },
    { id: 'gov-summary', role: 'status', live: 'polite' },
  ];
  for (const lr of liveRegions) {
    const elRe = new RegExp(`<[^>]*\\bid="${lr.id}"[^>]*>`);
    const em = html.match(elRe);
    assert.ok(em, `Missing live region #${lr.id}`);
    assert.match(em[0], new RegExp(`\\brole="${lr.role}"`), `#${lr.id} must have role="${lr.role}"`);
    assert.match(em[0], new RegExp(`\\baria-live="${lr.live}"`), `#${lr.id} must have aria-live="${lr.live}"`);
    assert.match(em[0], /\baria-atomic="true"/, `#${lr.id} must have aria-atomic="true"`);
  }

  // Tooltip and theme toggle assertions.
  const tooltipMatch = html.match(/<[^>]*\bid="graph-tooltip"[^>]*>/);
  assert.ok(tooltipMatch, 'Missing #graph-tooltip');
  assert.match(tooltipMatch[0], /\brole="tooltip"/, '#graph-tooltip must have role="tooltip"');

  const themeMatch = html.match(/<button[^>]*\bid="theme-btn"[^>]*>/);
  assert.ok(themeMatch, 'Missing #theme-btn');
  assert.match(themeMatch[0], /\baria-pressed="(true|false)"/, '#theme-btn must have aria-pressed');
});

test('app.css: attestation parameters use theme-aware highlight tokens', () => {
  const css = fs.readFileSync(path.join(__dirname, 'app.css'), 'utf8');
  assert.match(css, /\.param-row label\s*\{[^}]*color:\s*var\(--accent\)/);
  assert.match(css, /\.param-row input\s*\{[^}]*border:\s*1px solid var\(--accent\)/);
  assert.match(css, /\.param-row input\s*\{[^}]*background:\s*var\(--accent-bg\)/);
  assert.match(css, /\.attestation-card \.query-param\s*\{[^}]*color:\s*var\(--accent\)/);
  assert.match(css, /\.attestation-card \.query-param\s*\{[^}]*background:\s*var\(--accent-bg\)/);
});
