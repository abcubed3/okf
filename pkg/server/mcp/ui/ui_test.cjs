const test = require('node:test');
const assert = require('node:assert/strict');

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
