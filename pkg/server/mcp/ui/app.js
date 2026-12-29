(function (global) {
  'use strict';

  function hasOwn(obj, key) {
    return Boolean(obj) && Object.prototype.hasOwnProperty.call(obj, key);
  }

  function esc(s) {
    if (s == null) return '';
    return String(s)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function highlightQueryParameters(query, parameters) {
    var declared = Object.create(null);
    if (Array.isArray(parameters)) {
      parameters.forEach(function (parameter) {
        if (parameter && typeof parameter.name === 'string') declared[parameter.name] = true;
      });
    }

    var text = String(query || '');
    var html = '';
    var lastIndex = 0;
    var parameterPattern = /@[A-Za-z_][A-Za-z0-9_]*/g;
    var match;
    while ((match = parameterPattern.exec(text)) !== null) {
      html += esc(text.slice(lastIndex, match.index));
      var name = match[0].slice(1);
      html += hasOwn(declared, name)
        ? '<span class="query-param">' + esc(match[0]) + '</span>'
        : esc(match[0]);
      lastIndex = parameterPattern.lastIndex;
    }
    return html + esc(text.slice(lastIndex));
  }

  function safeDecodeURIComponent(s) {
    try {
      return decodeURIComponent(s);
    } catch (_) {
      return s;
    }
  }

  function stripHrefForConcept(href) {
    var s = String(href || '').trim();
    if (!s) return '';
    if (s.toLowerCase().indexOf('okf://concept/') === 0) {
      s = s.slice('okf://concept/'.length);
    }
    s = s.split('#')[0].split('?')[0];
    s = safeDecodeURIComponent(s);
    return s.replace(/\.md$/i, '');
  }

  function resolveConceptId(path, fromId, conceptsMap) {
    if (!path || !conceptsMap) return null;
    if (path.charAt(0) === '/') {
      var rootId = path.replace(/^\/+/, '');
      return hasOwn(conceptsMap, rootId) ? rootId : null;
    }
    if (fromId) {
      var parts = fromId.split('/');
      parts.pop();
      var hparts = path.split('/');
      var res = parts.slice();
      for (var i = 0; i < hparts.length; i++) {
        var p = hparts[i];
        if (p === '..') {
          res.pop();
        } else if (p && p !== '.') {
          res.push(p);
        }
      }
      var resolved = res.join('/');
      if (hasOwn(conceptsMap, resolved)) return resolved;
    }
    if (hasOwn(conceptsMap, path)) return path;
    var norm = path.replace(/^\.\//, '');
    if (hasOwn(conceptsMap, norm)) return norm;
    var keys = Object.keys(conceptsMap);
    for (var j = 0; j < keys.length; j++) {
      var cid = keys[j];
      if (cid === norm || cid.endsWith('/' + norm)) return cid;
    }
    return null;
  }

  function deriveTrustTier(fm) {
    if (!fm || !Array.isArray(fm.verified) || fm.verified.length === 0) {
      return 'unverified';
    }
    var genTime = null;
    if (fm.generated && fm.generated.at) {
      var parsedGen = Date.parse(fm.generated.at);
      if (isNaN(parsedGen)) return 'unverified';
      genTime = parsedGen;
    }
    var hasMachine = false;
    for (var i = 0; i < fm.verified.length; i++) {
      var v = fm.verified[i];
      var by = v && v.by ? String(v.by).trim() : '';
      if (!by) continue;
      if (genTime !== null) {
        var verTime = v.at ? Date.parse(v.at) : NaN;
        if (isNaN(verTime) || verTime < genTime) continue;
      }
      if (by.toLowerCase().indexOf('human:') === 0) return 'human-reviewed';
      hasMachine = true;
    }
    return hasMachine ? 'machine-confirmed' : 'unverified';
  }

  function extractInlineComputation(body) {
    var lines = String(body || '').replace(/\r\n?/g, '\n').split('\n');
    var inSection = false;
    var inFence = false;
    var fenceLines = [];
    for (var i = 0; i < lines.length; i++) {
      var trimmed = lines[i].trim();
      if (!inFence && trimmed.charAt(0) === '#') {
        var heading = trimmed.replace(/^#+\s*/, '').trim().toLowerCase();
        if (heading === 'computation') {
          inSection = true;
          continue;
        }
        if (inSection) break;
      }
      if (!inSection) continue;
      if (trimmed.indexOf('```') === 0) {
        if (inFence) return fenceLines.join('\n').trim();
        inFence = true;
        continue;
      }
      if (inFence) fenceLines.push(lines[i]);
    }
    return '';
  }

  function normalizeConcept(raw, graphNode) {
    var r = raw || {};
    var fm = r.frontmatter || {};
    var node = graphNode || {};
    var status = (fm.status || node.status || '').toLowerCase();
    var supersededBy = fm.superseded_by || fm.supersededBy || node.superseded_by || '';
    var staleAfter = fm.stale_after || fm.staleAfter || node.stale_after || '';
    var trustTier = r.trust_tier || fm.trust_tier || fm.trustTier || node.trust_tier || deriveTrustTier(fm);
    var body = r.body || '';
    var conceptType = fm.type || node.type || '';
    var typeLower = String(conceptType).trim().toLowerCase();
    var isAttestationType = typeLower === 'attested computation' || typeLower === 'attestation';
    var inlineComp = isAttestationType ? extractInlineComputation(body) : '';
    var legacyAttQuery = fm.attestation && fm.attestation.query ? String(fm.attestation.query).trim() : '';
    var resolvedQuery = r.resolved_query || legacyAttQuery || inlineComp || '';
    return {
      id: r.id || node.id || '',
      path: r.path || '',
      type: conceptType,
      title: fm.title || node.title || r.id || '',
      description: fm.description || node.description || '',
      resource: fm.resource || '',
      tags: Array.isArray(fm.tags) ? fm.tags : (Array.isArray(node.tags) ? node.tags : []),
      status: status,
      supersededBy: supersededBy,
      staleAfter: staleAfter,
      trustTier: trustTier,
      verified: Array.isArray(fm.verified) ? fm.verified : [],
      sources: Array.isArray(fm.sources) ? fm.sources : [],
      citations: Array.isArray(r.citations) ? r.citations : [],
      runtime: fm.runtime || (fm.attestation && fm.attestation.executor) || node.runtime || '',
      parameters: Array.isArray(fm.parameters) ? fm.parameters : [],
      computationPath: isAttestationType ? (fm.computation || '') : '',
      executor: isAttestationType ? (fm.executor || null) : null,
      attester: isAttestationType ? (fm.attester || null) : null,
      attestation: fm.attestation || null,
      sanctionedQuery: resolvedQuery,
      body: body,
      rawMarkdown: r._rawMarkdown || '',
    };
  }

  function isOfflineQAResult(res) {
    return Boolean(res && res.offline);
  }

  // Export testable pure helpers for Node smoke checks without DOM.
  if (typeof module !== 'undefined' && module.exports) {
    module.exports = {
      esc: esc,
      highlightQueryParameters: highlightQueryParameters,
      stripHrefForConcept: stripHrefForConcept,
      resolveConceptId: resolveConceptId,
      deriveTrustTier: deriveTrustTier,
      normalizeConcept: normalizeConcept,
      isOfflineQAResult: isOfflineQAResult,
    };
  }
  if (typeof document === 'undefined') {
    return;
  }

  var a11y = global.OKFA11y;
  var bridge = global.OKFMCPBridge;
  var md = global.OKFMarkdown;

  var state = {
    activeView: document.body.getAttribute('data-initial-view') || 'explorer',
    bundleTitle: 'OKF Bundle',
    okfVersion: '',
    logMarkdown: '',
    conceptsById: {},
    edges: [],
    backlinks: {},
    types: [],
    tags: [],
    activeConceptId: null,
    activeConceptDetail: null,
    conceptCache: {},
    searchMatchIds: null,
    lastToolInputArgs: null,
    asmDirection: 'bidirectional',
    asmEncoding: 'o200k_base',
    asmFormat: 'xml',
    asmResult: null,
    qaResult: null,
    skillMode: 'raw',
    skillResult: null,
    govResult: null,
    graph: null,
  };

  var pendingCount = 0;
  var streamPendingActive = false;
  var conceptReqSeq = 0;
  var qaAttReqSeq = 0;
  var rawReqSeq = 0;

  function showToast(msg, isErr) {
    var el = document.getElementById('toast-banner');
    if (!el) return;
    el.className = isErr ? 'toast-banner error' : 'toast-banner';
    el.hidden = false;
    a11y.announceLive(el, msg, {
      role: isErr ? 'alert' : 'status',
      politeness: isErr ? 'assertive' : 'polite',
    });
    clearTimeout(showToast._timer);
    showToast._timer = setTimeout(function () {
      el.hidden = true;
      a11y.announceLive(el, '', { role: 'status', politeness: 'polite' });
    }, 3500);
  }

  function setPending(isPending, label) {
    var badge = document.getElementById('pending-badge');
    if (isPending) {
      pendingCount++;
    } else {
      pendingCount = Math.max(0, pendingCount - 1);
    }
    if (!badge) return;
    badge.hidden = pendingCount === 0;
    if (isPending && label) {
      a11y.announceLive(badge, label, { role: 'status', politeness: 'polite' });
    } else if (pendingCount === 0) {
      a11y.announceLive(badge, '', { role: 'status', politeness: 'polite' });
    }
  }

  function syncThemeUI(isDark) {
    var sun = document.getElementById('sun-icon');
    var moon = document.getElementById('moon-icon');
    if (sun) sun.hidden = !isDark;
    if (moon) moon.hidden = isDark;
    a11y.syncPressedState(document.getElementById('theme-btn'), isDark);
  }

  function syncNavActive(activeId) {
    document.querySelectorAll('#exp-nav-tree .nav-item').forEach(function (el) {
      var isCurrent = el.getAttribute('data-id') === activeId;
      el.classList.toggle('active', isCurrent);
      if (isCurrent) el.setAttribute('aria-current', 'true');
      else el.removeAttribute('aria-current');
    });
  }

  function isResultError(res) {
    return Boolean(res && res.isError);
  }

  function canUseCapability(cap) {
    if (!global.parent || global.parent === global || !bridge.isConnected()) {
      return true;
    }
    return bridge.hasCapability(cap);
  }

  function applyCapabilityGating() {
    document.querySelectorAll('[data-cap]').forEach(function (el) {
      var cap = el.getAttribute('data-cap');
      if (el.id === 'qa-pin-btn') {
        el.hidden = !canUseCapability(cap) || !Boolean(state.qaResult && state.qaResult.answer);
        return;
      }
      el.hidden = !canUseCapability(cap);
    });
  }

  function switchView(viewName, opts) {
    var options = opts || {};
    state.activeView = viewName;
    document.querySelectorAll('.tab-btn').forEach(function (btn) {
      var active = btn.getAttribute('data-view') === viewName;
      btn.classList.toggle('active', active);
      btn.setAttribute('aria-selected', active ? 'true' : 'false');
    });
    document.querySelectorAll('.view-panel').forEach(function (panel) {
      var active = panel.getAttribute('data-view') === viewName;
      panel.hidden = !active;
      panel.classList.toggle('active', active);
    });
    if (viewName === 'explorer' && state.graph) {
      state.graph.fit();
    }
    if (!options.deferNetwork && viewName === 'governance' && !state.govResult) {
      runValidation();
    }
  }

  function extractStructured(result) {
    if (!result) return null;
    if (result.structuredContent && typeof result.structuredContent === 'object') {
      return result.structuredContent;
    }
    if (Array.isArray(result.content) && result.content[0] && result.content[0].text) {
      try {
        return JSON.parse(result.content[0].text);
      } catch (_) {
        return null;
      }
    }
    return null;
  }

  function extractText(result) {
    if (!result || !Array.isArray(result.content)) return '';
    return result.content.map(function (c) { return c.text || ''; }).join('\n');
  }

  function handleHostActionResult(res, successMsg, fallbackErrMsg) {
    if (isResultError(res)) {
      showToast(extractText(res) || fallbackErrMsg, true);
      return;
    }
    showToast(successMsg);
  }

  function bindMarkdownLinks(containerEl, fromConceptId) {
    containerEl.querySelectorAll('a.okf-link[data-okf-href]').forEach(function (a) {
      a.addEventListener('click', function (ev) {
        ev.preventDefault();
        var href = a.getAttribute('data-okf-href') || '';
        if (/^https?:\/\//i.test(href)) {
          bridge.openLink(href)
            .then(function (res) {
              if (isResultError(res)) {
                showToast(extractText(res) || 'Host declined to open link.', true);
              }
            })
            .catch(function (err) {
              showToast(err.message, true);
            });
          return;
        }
        if (/^hub:\/\//i.test(href)) {
          showToast('Hub URI cannot be opened directly in MCP App: ' + href, true);
          return;
        }
        if (href.charAt(0) === '#') return;
        var stripped = stripHrefForConcept(href);
        var targetId = resolveConceptId(stripped, fromConceptId, state.conceptsById);
        if (targetId) {
          switchView('explorer');
          inspectConcept(targetId);
        } else {
          showToast('Concept target not found: ' + href, true);
        }
      });
    });

    containerEl.querySelectorAll('a.okf-fn-link[data-fn]').forEach(function (a) {
      a.addEventListener('click', function (ev) {
        ev.preventDefault();
        var fid = a.getAttribute('data-fn') || '';
        var href = a.getAttribute('href') || '';
        var target = null;
        if (href.charAt(0) === '#') {
          var targetId = href.slice(1);
          var safeSel = targetId.replace(/["\\]/g, '\\$&');
          target = containerEl.querySelector('[id="' + safeSel + '"]') ||
            document.getElementById(targetId);
        }
        if (!target && fid) {
          var provList = document.getElementById('provenance-list');
          if (provList) {
            target = provList.querySelector('[data-source-id="' + fid.replace(/["\\]/g, '\\$&') + '"]');
          }
        }
        if (target && typeof target.scrollIntoView === 'function') {
          target.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
        }
      });
    });
  }

  function renderActiveBacklinks(conceptId) {
    var blSec = document.getElementById('detail-backlinks');
    var blList = document.getElementById('backlinks-list');
    if (!blSec || !blList) return;
    var bl = (conceptId && state.backlinks[conceptId]) || [];
    if (bl.length > 0) {
      blSec.hidden = false;
      blList.innerHTML = bl.map(function (fid) {
        var fc = state.conceptsById[fid];
        return '<li><button type="button" class="chip-btn" data-id="' + esc(fid) + '">' + esc((fc && fc.title) || fid) + '</button></li>';
      }).join('');
      blList.querySelectorAll('.chip-btn[data-id]').forEach(function (btn) {
        btn.addEventListener('click', function () {
          inspectConcept(btn.getAttribute('data-id'));
        });
      });
    } else {
      blSec.hidden = true;
      blList.innerHTML = '';
    }
  }

  function hydrateGraphPayload(payload) {
    if (!payload) return;
    state.bundleTitle = payload.title || 'OKF Bundle';
    state.okfVersion = payload.okf_version || '';
    state.logMarkdown = payload.log_markdown || '';
    state.conceptsById = Object.create(null);
    state.edges = Array.isArray(payload.edges) ? payload.edges : [];
    state.backlinks = Object.create(null);
    state.types = Array.isArray(payload.types) ? payload.types : [];
    state.tags = Array.isArray(payload.tags) ? payload.tags : [];

    var nodes = Array.isArray(payload.nodes) ? payload.nodes : [];
    nodes.forEach(function (n) {
      state.conceptsById[n.id] = n;
    });
    state.edges.forEach(function (e) {
      if (!hasOwn(state.backlinks, e.to)) state.backlinks[e.to] = [];
      state.backlinks[e.to].push(e.from);
    });

    document.getElementById('bundle-name').textContent = state.bundleTitle;
    var verEl = document.getElementById('bundle-version');
    if (state.okfVersion) {
      verEl.textContent = 'OKF v' + state.okfVersion;
      verEl.hidden = false;
    } else {
      verEl.hidden = true;
    }

    populateSelectors(nodes);
    if (state.graph) {
      state.graph.setData(nodes, state.edges, document.getElementById('exp-layout-select').value);
    }
    applyExplorerFilters();

    if (state.activeConceptId) {
      renderActiveBacklinks(state.activeConceptId);
      if (state.graph) state.graph.setActive(state.activeConceptId);
      syncNavActive(state.activeConceptId);
    }
  }

  function populateSelectors(nodes) {
    function fillSelect(id, items, defaultLabel) {
      var sel = document.getElementById(id);
      if (!sel) return;
      var cur = sel.value;
      sel.innerHTML = '<option value="">' + esc(defaultLabel) + '</option>' +
        items.map(function (v) { return '<option value="' + esc(v) + '">' + esc(v) + '</option>'; }).join('');
      if (items.indexOf(cur) !== -1) sel.value = cur;
    }

    fillSelect('exp-filter-type', state.types, 'All types');
    fillSelect('exp-filter-tag', state.tags, 'All tags');
    fillSelect('skill-type', state.types, 'All types');
    fillSelect('skill-tag', state.tags, 'All tags');

    var dl = document.getElementById('asm-id-list');
    if (dl) {
      dl.innerHTML = nodes.map(function (n) {
        return '<option value="' + esc(n.id) + '">' + esc(n.title || n.id) + '</option>';
      }).join('');
    }
  }

  function applyExplorerFilters() {
    var q = (document.getElementById('exp-search').value || '').trim().toLowerCase();
    var fType = document.getElementById('exp-filter-type').value;
    var fTag = document.getElementById('exp-filter-tag').value;
    var fStatus = document.getElementById('exp-filter-status').value;
    var fTrust = document.getElementById('exp-filter-trust').value;
    var hideDep = document.getElementById('exp-exclude-deprecated').checked;

    var visible = Object.create(null);
    var groups = Object.create(null);
    var count = 0;

    Object.keys(state.conceptsById).sort().forEach(function (id) {
      var c = state.conceptsById[id];
      var status = (c.status || '').toLowerCase();
      var effectiveStatus = status || 'stable';
      var trust = (c.trust_tier || 'unverified').toLowerCase();
      if (state.searchMatchIds && !hasOwn(state.searchMatchIds, id)) return;
      if (hideDep && status === 'deprecated') return;
      if (fType && c.type !== fType) return;
      if (fTag && (!Array.isArray(c.tags) || c.tags.indexOf(fTag) === -1)) return;
      if (fStatus && effectiveStatus !== fStatus) return;
      if (fTrust && trust !== fTrust) return;
      if (q && !state.searchMatchIds) {
        var hay = (id + ' ' + (c.title || '') + ' ' + (c.description || '') + ' ' + (c.tags || []).join(' ')).toLowerCase();
        if (hay.indexOf(q) === -1) return;
      }
      visible[id] = true;
      count++;
      var grp = c.type || 'Other';
      if (!hasOwn(groups, grp)) groups[grp] = [];
      groups[grp].push(c);
    });

    a11y.announceLive(
      document.getElementById('exp-count'),
      count + (count === 1 ? ' concept' : ' concepts'),
      { role: 'status', politeness: 'polite' }
    );

    var nav = document.getElementById('exp-nav-tree');
    nav.innerHTML = Object.keys(groups).sort().map(function (gName) {
      var dot = global.OKFGraph.typeColor(gName);
      var lis = groups[gName].map(function (c) {
        var isCurrent = state.activeConceptId === c.id;
        var cls = 'nav-item' + (isCurrent ? ' active' : '');
        var ariaCurrent = isCurrent ? ' aria-current="true"' : '';
        var lblCls = 'nav-item-label' + ((c.status || '').toLowerCase() === 'deprecated' ? ' nav-item-deprecated' : '');
        return '<li><button type="button" class="' + cls + '" data-id="' + esc(c.id) + '"' + ariaCurrent + '>' +
          '<span class="' + lblCls + '" title="' + esc(c.id) + '">' + esc(c.title || c.id) + '</span>' +
          '</button></li>';
      }).join('');
      return '<div class="nav-group-title"><span class="nav-dot" style="background:' + dot + '"></span>' + esc(gName) + '</div><ul class="nav-list">' + lis + '</ul>';
    }).join('');

    nav.querySelectorAll('.nav-item[data-id]').forEach(function (item) {
      item.addEventListener('click', function () {
        inspectConcept(item.getAttribute('data-id'));
      });
    });

    if (state.graph) {
      state.graph.setVisibleIds(visible);
    }
  }

  function formatResourceRefHTML(ref) {
    var val = String(ref || '').trim();
    if (!val) return '';
    if (/^https?:\/\//i.test(val)) {
      return '<a href="#" class="okf-link" data-okf-href="' + esc(val) + '">' + esc(val) + '</a>';
    }
    var resolved = resolveConceptId(stripHrefForConcept(val), '', state.conceptsById);
    if (resolved) {
      return '<a href="#" class="okf-link" data-okf-href="' + esc(val) + '"><code>' + esc(val) + '</code></a>';
    }
    return '<code>' + esc(val) + '</code>';
  }

  function renderAttestationCardHTML(c, uidPrefix) {
    var hasAtt = Boolean(c.runtime || c.sanctionedQuery || c.computationPath || c.executor || c.attester || c.attestation);
    if (!hasAtt) return '';

    var execRes = (c.executor && c.executor.resource) || (c.attestation && c.attestation.executor) || '';
    var attRes = (c.attester && c.attester.resource) || (c.attestation && c.attestation.attester) || '';
    var receipts = (c.executor && Array.isArray(c.executor.receipt)) ? c.executor.receipt : [];
    var html = '<div class="attestation-card">';
    html += '<div class="att-header"><strong>Attested Computation (Read-Only)</strong>';
    if (c.runtime) html += '<span class="tag-pill">' + esc(c.runtime) + '</span>';
    html += '</div>';
    if (execRes || attRes || receipts.length > 0) {
      html += '<div class="att-meta">';
      if (execRes) html += '<span>Executor: ' + formatResourceRefHTML(execRes) + '</span>';
      if (attRes) html += '<span>Attester: ' + formatResourceRefHTML(attRes) + '</span>';
      if (receipts.length > 0) {
        html += '<span>Receipt: ' + receipts.map(function (r) { return '<code>' + esc(r) + '</code>'; }).join(', ') + '</span>';
      }
      html += '</div>';
    }
    if (c.sanctionedQuery) {
      html += '<pre><code id="' + esc(uidPrefix) + '-query">' +
        highlightQueryParameters(c.sanctionedQuery, c.parameters) + '</code></pre>';
    } else if (c.computationPath) {
      html += '<div class="muted-note">Computation file reference: <code>' + esc(c.computationPath) + '</code></div>';
    }
    if (Array.isArray(c.parameters) && c.parameters.length > 0) {
      html += '<div class="param-builder"><strong>Parameters (Preview Only)</strong>';
      c.parameters.forEach(function (p, idx) {
        var req = p.required ? ' *' : '';
        var inputId = uidPrefix + '-param-' + idx;
        html += '<div class="param-row">' +
          '<label for="' + esc(inputId) + '">' + esc(p.name) + ' (' + esc(p.type) + ')' + req + '</label>' +
          '<input id="' + esc(inputId) + '" type="text" class="param-preview-input" data-prefix="' + esc(uidPrefix) + '" data-param="' + esc(p.name) + '" placeholder="' + esc(p.type) + '">' +
          '</div>';
      });
      html += '<div class="muted-note" id="' + esc(uidPrefix) + '-preview-out"></div></div>';
    }
    html += '</div>';
    return html;
  }

  function wireParameterPreview(containerEl) {
    containerEl.querySelectorAll('.param-preview-input').forEach(function (inp) {
      inp.addEventListener('input', function () {
        var prefix = inp.getAttribute('data-prefix');
        var pairs = [];
        containerEl.querySelectorAll('.param-preview-input[data-prefix="' + prefix + '"]').forEach(function (other) {
          if (other.value) pairs.push('@' + other.getAttribute('data-param') + '=' + JSON.stringify(other.value));
        });
        var outEl = document.getElementById(prefix + '-preview-out');
        if (outEl) {
          outEl.textContent = pairs.length ? 'Preview binding: ' + pairs.join(', ') : '';
        }
      });
    });
  }

  function renderConceptDetail(raw) {
    var node = state.conceptsById[raw.id];
    var c = normalizeConcept(raw, node);
    state.activeConceptId = c.id;
    state.activeConceptDetail = c;
    state.conceptCache[c.id] = raw;
    rawReqSeq++;

    document.getElementById('exp-log-overlay').hidden = true;
    document.getElementById('exp-detail-empty').style.display = 'none';
    document.getElementById('exp-detail-content').hidden = false;
    document.getElementById('detail-raw-drawer').hidden = true;
    document.getElementById('graph-hint').style.display = 'none';

    var typeEl = document.getElementById('detail-type');
    typeEl.textContent = c.type || 'Concept';
    typeEl.style.background = global.OKFGraph.typeColor(c.type);
    document.getElementById('detail-id').textContent = c.id;
    document.getElementById('detail-title').textContent = c.title || c.id;
    document.getElementById('detail-description').textContent = c.description || '—';

    var resEl = document.getElementById('detail-resource');
    if (c.resource && /^https?:\/\//i.test(c.resource)) {
      resEl.innerHTML = '<a href="#" class="okf-link" data-okf-href="' + esc(c.resource) + '">' + esc(c.resource) + '</a>';
      bindMarkdownLinks(resEl, c.id);
    } else {
      resEl.textContent = c.resource || '—';
    }

    document.getElementById('detail-tags').innerHTML = c.tags.length
      ? c.tags.map(function (t) { return '<span class="tag-pill">' + esc(t) + '</span>'; }).join('')
      : '—';

    // Trust & Lifecycle Strip
    var trustParts = [];
    if (c.status) {
      trustParts.push('<span class="trust-badge status-' + esc(c.status) + '">' + esc(c.status) + '</span>');
    }
    if (c.supersededBy) {
      trustParts.push('<span class="trust-badge status-deprecated">Superseded by <button type="button" class="link-inline" id="superseded-link-btn">' + esc(c.supersededBy) + '</button></span>');
    }
    var verifiedTitle = '';
    if (c.verified.length > 0) {
      verifiedTitle = c.verified.map(function (v) {
        return (v.by || '') + (v.at ? ' @ ' + v.at : '');
      }).filter(Boolean).join('; ');
    }
    var tierSummary = c.trustTier;
    if (c.verified.length > 0 && c.verified[0].by) {
      tierSummary += ' (' + c.verified[0].by + (c.verified[0].at ? ' · ' + c.verified[0].at.slice(0, 10) : '') + ')';
    }
    trustParts.push('<span class="trust-badge tier-' + esc(c.trustTier) + '"' + (verifiedTitle ? ' title="' + esc(verifiedTitle) + '"' : '') + '>' + esc(tierSummary) + '</span>');

    if (c.staleAfter) {
      var parsedStale = Date.parse(c.staleAfter);
      if (isNaN(parsedStale)) {
        trustParts.push('<span class="trust-badge tier-unverified">stale_after: ' + esc(c.staleAfter) + '</span>');
      } else {
        var isStale = parsedStale <= Date.now();
        trustParts.push('<span class="trust-badge ' + (isStale ? 'freshness-stale' : 'freshness-ok') + '">' +
          (isStale ? 'Stale' : 'Fresh') + ' (stale_after: ' + esc(c.staleAfter) + ')</span>');
      }
    }
    var trustEl = document.getElementById('detail-trust');
    trustEl.innerHTML = trustParts.join('');
    var supBtn = document.getElementById('superseded-link-btn');
    if (supBtn) {
      supBtn.addEventListener('click', function () {
        if (/^https?:\/\//i.test(c.supersededBy)) {
          bridge.openLink(c.supersededBy)
            .then(function (res) {
              if (isResultError(res)) {
                showToast(extractText(res) || 'Host declined to open link.', true);
              }
            })
            .catch(function (err) { showToast(err.message, true); });
        } else {
          var target = resolveConceptId(stripHrefForConcept(c.supersededBy), c.id, state.conceptsById);
          if (target) inspectConcept(target);
          else showToast('Superseded target not found: ' + c.supersededBy, true);
        }
      });
    }

    var attEl = document.getElementById('detail-attestation');
    attEl.innerHTML = renderAttestationCardHTML(c, 'exp-att');
    wireParameterPreview(attEl);
    bindMarkdownLinks(attEl, c.id);

    var bodyEl = document.getElementById('detail-body');
    bodyEl.innerHTML = md.render(c.body, { idPrefix: 'exp-' });
    bindMarkdownLinks(bodyEl, c.id);

    // Backlinks
    renderActiveBacklinks(c.id);

    // Provenance sources
    var provSec = document.getElementById('detail-provenance');
    var provList = document.getElementById('provenance-list');
    if (c.sources.length > 0) {
      provSec.hidden = false;
      provList.innerHTML = c.sources.map(function (s, idx) {
        var res = s.resource || s.uri || '';
        var linkHtml = /^https?:\/\//i.test(res)
          ? '<a href="#" class="okf-link" data-okf-href="' + esc(res) + '">' + esc(s.title || res) + '</a>'
          : esc(s.title || res || ('Source ' + (idx + 1)));
        var metaParts = [];
        if (s.id) metaParts.push('ID: <code>' + esc(s.id) + '</code>');
        if (s.author) metaParts.push('Author: ' + esc(s.author));
        if (s.usage_count) metaParts.push('Usage: ' + esc(s.usage_count));
        var cardAttrs = s.id ? ' id="provenance-src-' + esc(s.id) + '" data-source-id="' + esc(s.id) + '"' : '';
        return '<div class="info-card"' + cardAttrs + '><div><strong>' + linkHtml + '</strong></div>' +
          (metaParts.length ? '<div class="muted-note">' + metaParts.join(' · ') + '</div>' : '') +
          '</div>';
      }).join('');
      bindMarkdownLinks(provList, c.id);
    } else {
      provSec.hidden = true;
    }

    // Legacy citations
    var citSec = document.getElementById('detail-citations');
    var citList = document.getElementById('citations-list');
    if (c.citations.length > 0) {
      citSec.hidden = false;
      citList.innerHTML = c.citations.map(function (cit) {
        var uri = cit.uri || '';
        var link = /^https?:\/\//i.test(uri)
          ? '<a href="#" class="okf-link" data-okf-href="' + esc(uri) + '">' + esc(cit.title || uri) + '</a>'
          : esc(cit.title || uri);
        return '<div class="info-card">[' + esc(cit.number) + '] ' + link + '</div>';
      }).join('');
      bindMarkdownLinks(citList, c.id);
    } else {
      citSec.hidden = true;
    }

    if (state.graph) state.graph.setActive(c.id);
    syncNavActive(c.id);
  }

  function inspectConcept(id) {
    if (!id) return;
    var reqId = ++conceptReqSeq;
    setPending(true, 'Loading ' + id + '...');
    bridge.callTool('get_concept', { id: id })
      .then(function (res) {
        setPending(false);
        if (reqId !== conceptReqSeq) return;
        if (isResultError(res)) {
          showToast(extractText(res) || ('Failed to load concept: ' + id), true);
          return;
        }
        var data = extractStructured(res);
        if (data && data.id) {
          data._rawMarkdown = extractText(res);
          renderConceptDetail(data);
        }
      })
      .catch(function (err) {
        setPending(false);
        if (reqId !== conceptReqSeq) return;
        showToast(err.message, true);
      });
  }

  function loadBundleGraphFromTool() {
    return bridge.callTool('get_bundle_graph', {})
      .then(function (res) {
        setPending(false);
        if (isResultError(res)) {
          showToast(extractText(res) || 'Failed to load bundle graph.', true);
          return;
        }
        var data = extractStructured(res);
        if (data) hydrateGraphPayload(data);
      })
      .catch(function (err) {
        setPending(false);
        showToast(err.message, true);
      });
  }

  function loadBundleGraph() {
    setPending(true, 'Refreshing graph...');
    if (!bridge.hasCapability('serverResources')) {
      return loadBundleGraphFromTool();
    }
    return bridge.readResource('okf://graph.json')
      .then(function (res) {
        if (!res || !Array.isArray(res.contents) || !res.contents[0] || !res.contents[0].text) {
          throw new Error('Empty graph resource payload');
        }
        var parsed = JSON.parse(res.contents[0].text);
        setPending(false);
        hydrateGraphPayload(parsed);
      })
      .catch(function () {
        return loadBundleGraphFromTool();
      });
  }

  function runAssemble() {
    var id = document.getElementById('asm-id-input').value.trim();
    if (!id) {
      showToast('Select a starting concept ID first.', true);
      return;
    }
    var depth = Number(document.getElementById('asm-depth').value);
    var maxTokens = Math.max(1, Math.min(50000, Number(document.getElementById('asm-max-tokens').value) || 4000));
    var rawMaxChars = document.getElementById('asm-max-chars').value.trim();
    var maxChars = rawMaxChars ? Math.max(1, Math.min(200000, Number(rawMaxChars) || 0)) : 0;
    var payload = {
      id: id,
      depth: depth,
      direction: state.asmDirection,
      max_tokens: maxTokens,
      token_encoding: state.asmEncoding,
      format: state.asmFormat,
    };
    if (maxChars > 0) {
      payload.max_chars = maxChars;
    }
    setPending(true, 'Assembling context...');
    bridge.callTool('assemble_context', payload).then(function (res) {
      setPending(false);
      if (isResultError(res)) {
        showToast(extractText(res) || 'Context assembly failed.', true);
        return;
      }
      var data = extractStructured(res);
      if (data) renderAssemblyResult(data, maxTokens, maxChars);
    }).catch(function (err) {
      setPending(false);
      showToast(err.message, true);
    });
  }

  function renderAssemblyResult(res, requestedMaxTokens, requestedMaxChars) {
    state.asmResult = res;
    var maxTokens = requestedMaxTokens || Number(document.getElementById('asm-max-tokens').value) || 4000;
    var rawCharsVal = document.getElementById('asm-max-chars').value.trim();
    var maxChars = requestedMaxChars !== undefined
      ? requestedMaxChars
      : (rawCharsVal ? Number(rawCharsVal) || 0 : 0);
    var totalTokens = res.totalTokens || 0;
    var totalChars = res.totalCharacters || 0;
    var activeEncoding = res.encoding || state.asmEncoding || 'o200k_base';

    var encLabel = document.getElementById('asm-encoding-label');
    if (encLabel) encLabel.textContent = activeEncoding;
    document.getElementById('asm-tokens-summary').textContent = totalTokens + ' / ' + maxTokens;
    document.getElementById('asm-chars-summary').textContent = maxChars > 0
      ? (totalChars + ' / ' + maxChars)
      : (totalChars + ' chars');

    var tokPct = Math.min(100, Math.round((totalTokens / maxTokens) * 100));
    var chrPct = maxChars > 0 ? Math.min(100, Math.round((totalChars / maxChars) * 100)) : 0;

    var tokBar = document.getElementById('asm-tokens-bar');
    tokBar.style.width = tokPct + '%';
    tokBar.className = 'meter-fill' + (tokPct > 90 ? ' danger' : tokPct > 70 ? ' warn' : '');

    var chrBar = document.getElementById('asm-chars-bar');
    chrBar.style.width = chrPct + '%';
    chrBar.className = 'meter-fill' + (chrPct > 90 ? ' danger' : chrPct > 70 ? ' warn' : '');

    var nodes = Array.isArray(res.nodes) ? res.nodes : [];
    var listEl = document.getElementById('asm-nodes-list');
    if (nodes.length === 0) {
      listEl.innerHTML = '<div class="muted-note">No nodes included.</div>';
    } else {
      listEl.innerHTML = nodes.map(function (n) {
        var pct = Math.min(100, Math.round(((n.tokens || 0) / maxTokens) * 100));
        return '<div class="node-stat-row" data-id="' + esc(n.id) + '" tabindex="0" role="button">' +
          '<div class="node-stat-top"><strong>' + esc(n.id) + '</strong><span>' + esc(n.tokens) + ' tok · ' + esc(n.characters) + ' ch (' + pct + '%)</span></div>' +
          '<div class="meter-track"><div class="meter-fill" style="width:' + pct + '%"></div></div>' +
          '</div>';
      }).join('');
      listEl.querySelectorAll('.node-stat-row[data-id]').forEach(function (row) {
        function activate() {
          var nid = row.getAttribute('data-id');
          switchView('explorer');
          inspectConcept(nid);
        }
        row.addEventListener('click', activate);
        row.addEventListener('keydown', function (ev) {
          if (ev.key === 'Enter' || ev.key === ' ') {
            ev.preventDefault();
            activate();
          }
        });
      });
    }

    document.getElementById('asm-output-code').textContent = res.context || '';
  }

  function runAsk() {
    var query = document.getElementById('qa-query-input').value.trim();
    if (!query) {
      showToast('Enter a question first.', true);
      return;
    }
    var seed = document.getElementById('qa-seed-input').value.trim();
    var depth = Number(document.getElementById('qa-depth-input').value);
    var args = { query: query };
    if (seed) args.seed_concept = seed;
    if (!isNaN(depth)) args.depth = depth;

    setPending(true, 'Querying bundle...');
    bridge.callTool('ask_knowledge_base', args)
      .then(function (res) {
        setPending(false);
        if (isResultError(res)) {
          showToast(extractText(res) || 'Knowledge base query failed.', true);
          return;
        }
        var data = extractStructured(res);
        if (data) renderQAResult(data);
      })
      .catch(function (err) {
        setPending(false);
        showToast(err.message, true);
      });
  }

  function renderQAResult(res) {
    state.qaResult = res;
    if (res.query) document.getElementById('qa-query-input').value = res.query;

    var answer = res.answer || '';
    document.getElementById('qa-offline-banner').hidden = !isOfflineQAResult(res);

    var ansEl = document.getElementById('qa-answer-body');
    ansEl.innerHTML = md.render(answer, { idPrefix: 'qa-' });
    bindMarkdownLinks(ansEl, res.seedConcept || '');

    var trailEl = document.getElementById('qa-trail');
    var refs = Array.isArray(res.referencedConcepts) ? res.referencedConcepts : [];
    trailEl.hidden = !res.seedConcept && refs.length === 0;
    document.getElementById('qa-pin-btn').hidden = !canUseCapability('updateModelContext') || !answer;

    var seedWrap = document.getElementById('qa-seed-chip');
    seedWrap.innerHTML = res.seedConcept
      ? '<button type="button" class="chip-btn" data-id="' + esc(res.seedConcept) + '">' + esc(res.seedConcept) + '</button>'
      : '<span class="muted-note">None</span>';

    var refWrap = document.getElementById('qa-ref-chips');
    refWrap.innerHTML = refs.map(function (id) {
      return '<button type="button" class="chip-btn" data-id="' + esc(id) + '">' + esc(id) + '</button>';
    }).join('');

    trailEl.querySelectorAll('.chip-btn[data-id]').forEach(function (btn) {
      btn.addEventListener('click', function () {
        switchView('explorer');
        inspectConcept(btn.getAttribute('data-id'));
      });
    });

    hydrateQAAttestations(res);
  }

  function hydrateQAAttestations(res) {
    var reqId = ++qaAttReqSeq;
    var attListEl = document.getElementById('qa-attestations-list');
    var fallbackWrap = document.getElementById('qa-fallback-queries');
    var fallbackList = document.getElementById('qa-fallback-list');
    attListEl.innerHTML = '';
    fallbackWrap.hidden = true;
    fallbackList.innerHTML = '';

    var ids = [];
    if (res.seedConcept) ids.push(res.seedConcept);
    (res.referencedConcepts || []).forEach(function (id) {
      if (ids.indexOf(id) === -1) ids.push(id);
    });

    var attQueries = Array.isArray(res.attestations) ? res.attestations.slice() : [];
    if (ids.length === 0) {
      renderFallbackQueries(attQueries, fallbackWrap, fallbackList);
      return;
    }

    setPending(true, 'Loading attestations...');
    Promise.all(ids.map(function (id) {
      if (hasOwn(state.conceptCache, id)) return Promise.resolve(state.conceptCache[id]);
      return bridge.callTool('get_concept', { id: id })
        .then(function (r) {
          if (isResultError(r)) return null;
          var d = extractStructured(r);
          if (d && d.id) {
            d._rawMarkdown = extractText(r);
            state.conceptCache[id] = d;
          }
          return d;
        })
        .catch(function () { return null; });
    })).then(function (concepts) {
      setPending(false);
      if (reqId !== qaAttReqSeq) return;
      var unmatched = attQueries.slice();
      var cards = [];
      concepts.forEach(function (raw, idx) {
        if (!raw) return;
        var norm = normalizeConcept(raw, state.conceptsById[raw.id]);
        var tLower = String(norm.type || '').trim().toLowerCase();
        if (tLower === 'attested computation' || tLower === 'attestation' || Boolean(norm.sanctionedQuery)) {
          if (norm.sanctionedQuery) {
            var matchIdx = unmatched.indexOf(norm.sanctionedQuery);
            if (matchIdx !== -1) unmatched.splice(matchIdx, 1);
          }
          cards.push({ concept: norm, idx: idx });
        }
      });

      if (cards.length === 0 && unmatched.length === 0) {
        attListEl.innerHTML = '<div class="muted-note">No attested computations referenced in this answer.</div>';
        return;
      }

      attListEl.innerHTML = cards.map(function (item) {
        return '<div class="info-card"><div><strong>' + esc(item.concept.title) + '</strong> <span class="detail-id">' + esc(item.concept.id) + '</span></div>' +
          renderAttestationCardHTML(item.concept, 'qa-att-' + item.idx) + '</div>';
      }).join('');
      wireParameterPreview(attListEl);
      bindMarkdownLinks(attListEl, res.seedConcept || '');
      renderFallbackQueries(unmatched, fallbackWrap, fallbackList);
    }).catch(function () {
      setPending(false);
    });
  }

  function renderFallbackQueries(queries, wrap, listEl) {
    if (!queries || queries.length === 0) return;
    wrap.hidden = false;
    listEl.innerHTML = queries.map(function (q) {
      return '<div class="attestation-card"><pre><code>' + esc(q) + '</code></pre></div>';
    }).join('');
  }

  function runSkillExport() {
    var name = document.getElementById('skill-name').value.trim() || 'okf-domain-knowledge';
    var desc = document.getElementById('skill-desc').value.trim();
    var tag = document.getElementById('skill-tag').value;
    var type = document.getElementById('skill-type').value;
    var incAtt = document.getElementById('skill-attestations').checked;

    var errBanner = document.getElementById('skill-error-banner');
    errBanner.hidden = true;
    a11y.announceLive(errBanner, '', { role: 'alert', politeness: 'assertive' });
    setPending(true, 'Exporting skill...');

    var args = { name: name, include_attestations: incAtt };
    if (desc) args.description = desc;
    if (tag) args.tag = tag;
    if (type) args.type = type;

    bridge.callTool('export_agent_skill', args)
      .then(function (res) {
        setPending(false);
        if (isResultError(res)) {
          errBanner.hidden = false;
          a11y.announceLive(errBanner, extractText(res) || 'Failed to export skill.', {
            role: 'alert',
            politeness: 'assertive',
          });
          return;
        }
        var data = extractStructured(res);
        if (data) renderSkillResult(data);
      })
      .catch(function (err) {
        setPending(false);
        errBanner.hidden = false;
        a11y.announceLive(errBanner, err.message, {
          role: 'alert',
          politeness: 'assertive',
        });
      });
  }

  function renderSkillResult(res) {
    state.skillResult = res;
    if (res.name) document.getElementById('skill-name').value = res.name;
    var text = res.skillMarkdown || '';
    var lines = text ? text.split('\n').length : 0;
    document.getElementById('skill-stats').textContent = text.length + ' chars · ' + lines + ' lines';
    document.getElementById('skill-raw-code').textContent = text;
    var renEl = document.getElementById('skill-rendered-wrap');
    renEl.innerHTML = md.render(text, { stripFrontmatter: true, idPrefix: 'skill-' });
    bindMarkdownLinks(renEl, '');
    document.getElementById('skill-error-banner').hidden = true;
  }

  function runValidation() {
    setPending(true, 'Validating bundle...');
    bridge.callTool('validate_bundle', {})
      .then(function (res) {
        setPending(false);
        if (isResultError(res)) {
          showToast(extractText(res) || 'Bundle validation failed.', true);
          return;
        }
        var data = extractStructured(res);
        if (data) {
          state.govResult = data;
          renderGovernanceResult(data);
        }
      })
      .catch(function (err) {
        setPending(false);
        showToast(err.message, true);
      });
  }

  function renderGovernanceResult(res) {
    var sum = document.getElementById('gov-summary');
    var sumHtml =
      '<span class="trust-badge ' + (res.valid ? 'status-stable' : 'status-deprecated') + '">' + (res.valid ? 'Valid' : 'Has Errors') + '</span>' +
      '<span class="trust-badge status-deprecated">' + esc(res.error_count || 0) + ' Errors</span>' +
      '<span class="trust-badge status-draft">' + esc(res.warning_count || 0) + ' Warnings</span>';
    var sumText = (res.valid ? 'Valid' : 'Has Errors') + ', ' + (res.error_count || 0) + ' Errors, ' + (res.warning_count || 0) + ' Warnings';
    a11y.announceLive(sum, sumText, {
      role: 'status',
      politeness: 'polite',
      html: sumHtml,
    });

    var filter = document.getElementById('gov-severity-filter').value;
    var issues = (res.issues || []).filter(function (iss) {
      return !filter || iss.severity === filter;
    });

    var tbody = document.getElementById('gov-issues-body');
    if (issues.length === 0) {
      tbody.innerHTML = '<tr><td colspan="4" class="muted-note">No issues matching the current filter.</td></tr>';
      return;
    }
    tbody.innerHTML = issues.map(function (iss) {
      var idCell = iss.concept_id && state.conceptsById[iss.concept_id]
        ? '<button type="button" class="chip-btn" data-id="' + esc(iss.concept_id) + '">' + esc(iss.concept_id) + '</button>'
        : esc(iss.concept_id || '—');
      return '<tr>' +
        '<td><span class="sev-pill ' + esc(iss.severity) + '">' + esc(iss.severity) + '</span></td>' +
        '<td>' + idCell + '</td>' +
        '<td><code>' + esc(iss.path || '—') + '</code></td>' +
        '<td>' + esc(iss.message) + '</td>' +
        '</tr>';
    }).join('');
    tbody.querySelectorAll('.chip-btn[data-id]').forEach(function (btn) {
      btn.addEventListener('click', function () {
        switchView('explorer');
        inspectConcept(btn.getAttribute('data-id'));
      });
    });
  }

  function setSegmentedActive(groupId, attr, value) {
    var group = document.getElementById(groupId);
    if (!group) return;
    a11y.setSegmentedGroupValue(group, attr, value);
  }

  function syncAssemblerMaxTokens(val) {
    var clamped = Math.max(1, Math.min(50000, Number(val) || 4000));
    var range = document.getElementById('asm-max-tokens-range');
    var input = document.getElementById('asm-max-tokens');
    if (range) range.value = clamped;
    if (input) input.value = clamped;
    return clamped;
  }

  function syncAssemblerMaxChars(val) {
    if (val === '' || val === null || val === undefined) {
      var emptyInput = document.getElementById('asm-max-chars');
      if (emptyInput) emptyInput.value = '';
      return 0;
    }
    var clamped = Math.max(1, Math.min(200000, Number(val) || 16000));
    var range = document.getElementById('asm-max-chars-range');
    var input = document.getElementById('asm-max-chars');
    if (range) range.value = clamped;
    if (input) input.value = clamped;
    return clamped;
  }

  function handleToolInput(params) {
    var args = (params && params.arguments) || {};
    state.lastToolInputArgs = args;

    var isAssemblerInput = Boolean(
      (args.depth !== undefined && args.seed_concept === undefined && args.query === undefined) ||
      args.direction !== undefined ||
      args.max_tokens !== undefined ||
      args.token_encoding !== undefined ||
      args.max_chars !== undefined ||
      args.format !== undefined
    );
    var isSkillInput = Boolean(
      args.name !== undefined ||
      args.description !== undefined ||
      args.include_attestations !== undefined
    );
    var isQAInput = Boolean(
      args.seed_concept !== undefined ||
      (args.query !== undefined &&
        args.type === undefined &&
        args.tag === undefined &&
        args.exclude_deprecated === undefined &&
        (state.activeView === 'qa' || args.depth !== undefined))
    );
    var isSearchInput = Boolean(
      !isSkillInput && !isQAInput && (
        args.query !== undefined ||
        args.type !== undefined ||
        args.tag !== undefined ||
        args.exclude_deprecated !== undefined
      )
    );

    if (args.id) {
      var asmInput = document.getElementById('asm-id-input');
      if (isAssemblerInput || state.activeView === 'assembler' || !asmInput.value) {
        asmInput.value = args.id;
      }
    }
    if (isAssemblerInput) {
      if (args.depth !== undefined) {
        var d = Math.max(0, Math.min(10, Number(args.depth) || 0));
        document.getElementById('asm-depth').value = d;
        document.getElementById('asm-depth-val').textContent = String(d);
      }
      if (args.direction) {
        state.asmDirection = String(args.direction);
        setSegmentedActive('asm-direction-group', 'data-dir', state.asmDirection);
      }
      if (args.max_tokens !== undefined) {
        syncAssemblerMaxTokens(args.max_tokens);
      }
      if (args.token_encoding) {
        state.asmEncoding = String(args.token_encoding);
        setSegmentedActive('asm-encoding-group', 'data-enc', state.asmEncoding);
        var encLabel = document.getElementById('asm-encoding-label');
        if (encLabel) encLabel.textContent = state.asmEncoding;
      }
      if (args.max_chars !== undefined) {
        syncAssemblerMaxChars(args.max_chars);
      }
      if (args.format) {
        state.asmFormat = String(args.format);
        setSegmentedActive('asm-format-group', 'data-fmt', state.asmFormat);
      }
    }

    if (isQAInput) {
      if (args.query !== undefined) document.getElementById('qa-query-input').value = args.query;
      if (args.seed_concept !== undefined) document.getElementById('qa-seed-input').value = args.seed_concept;
      if (args.depth !== undefined) document.getElementById('qa-depth-input').value = args.depth;
    }

    if (isSkillInput) {
      if (args.name !== undefined) document.getElementById('skill-name').value = args.name;
      if (args.description !== undefined) document.getElementById('skill-desc').value = args.description;
      if (args.tag !== undefined) document.getElementById('skill-tag').value = args.tag;
      if (args.type !== undefined) document.getElementById('skill-type').value = args.type;
      if (args.include_attestations !== undefined) {
        document.getElementById('skill-attestations').checked = Boolean(args.include_attestations);
      }
    }

    if (isSearchInput) {
      if (args.query !== undefined) document.getElementById('exp-search').value = args.query;
      if (args.type !== undefined) document.getElementById('exp-filter-type').value = args.type;
      if (args.tag !== undefined) document.getElementById('exp-filter-tag').value = args.tag;
      if (args.exclude_deprecated !== undefined) {
        document.getElementById('exp-exclude-deprecated').checked = Boolean(args.exclude_deprecated);
      }
      state.searchMatchIds = null;
      applyExplorerFilters();
    }
  }

  function handleToolResult(result) {
    if (streamPendingActive) {
      streamPendingActive = false;
      setPending(false);
    }
    if (!result) return;
    if (isResultError(result)) {
      showToast(extractText(result) || 'Tool returned an error', true);
      return;
    }
    var data = extractStructured(result);
    if (!data) return;

    if (Array.isArray(data.concepts)) {
      if (Object.keys(state.conceptsById).length === 0) {
        hydrateGraphPayload({ title: state.bundleTitle, nodes: data.concepts, edges: [], types: [], tags: [] });
      } else if (data.concepts.length < Object.keys(state.conceptsById).length ||
        (state.lastToolInputArgs && (state.lastToolInputArgs.query || state.lastToolInputArgs.type || state.lastToolInputArgs.tag))) {
        var matchSet = {};
        data.concepts.forEach(function (c) {
          if (c && c.id) matchSet[c.id] = true;
        });
        state.searchMatchIds = matchSet;
        applyExplorerFilters();
      } else {
        state.searchMatchIds = null;
        applyExplorerFilters();
      }
      switchView('explorer');
      if (data.concepts.length > 0 && !state.activeConceptId) {
        inspectConcept(data.concepts[0].id);
      }
    } else if (data.frontmatter && data.id) {
      data._rawMarkdown = extractText(result);
      switchView('explorer');
      renderConceptDetail(data);
    } else if (hasOwn(data, 'totalTokens')) {
      var reqMaxTokens = state.lastToolInputArgs && state.lastToolInputArgs.max_tokens
        ? syncAssemblerMaxTokens(state.lastToolInputArgs.max_tokens)
        : undefined;
      var reqMaxChars = state.lastToolInputArgs && state.lastToolInputArgs.max_chars
        ? syncAssemblerMaxChars(state.lastToolInputArgs.max_chars)
        : 0;
      if (data.encoding) {
        state.asmEncoding = String(data.encoding);
        setSegmentedActive('asm-encoding-group', 'data-enc', state.asmEncoding);
      }
      switchView('assembler');
      renderAssemblyResult(data, reqMaxTokens, reqMaxChars);
    } else if (hasOwn(data, 'answer')) {
      switchView('qa');
      renderQAResult(data);
    } else if (hasOwn(data, 'skillMarkdown')) {
      switchView('skill');
      renderSkillResult(data);
    } else if (Array.isArray(data.issues)) {
      switchView('governance');
      state.govResult = data;
      renderGovernanceResult(data);
    }
  }

  function bindUIEvents() {
    var tabButtons = Array.prototype.slice.call(document.querySelectorAll('.tab-btn'));
    tabButtons.forEach(function (btn, idx) {
      btn.addEventListener('click', function () {
        switchView(btn.getAttribute('data-view'));
      });
      btn.addEventListener('keydown', function (ev) {
        var nextIdx = -1;
        if (ev.key === 'ArrowRight') nextIdx = (idx + 1) % tabButtons.length;
        else if (ev.key === 'ArrowLeft') nextIdx = (idx - 1 + tabButtons.length) % tabButtons.length;
        else if (ev.key === 'Home') nextIdx = 0;
        else if (ev.key === 'End') nextIdx = tabButtons.length - 1;
        if (nextIdx !== -1) {
          ev.preventDefault();
          tabButtons[nextIdx].focus();
          switchView(tabButtons[nextIdx].getAttribute('data-view'));
        }
      });
    });

    document.getElementById('refresh-btn').addEventListener('click', function () {
      state.conceptCache = {};
      state.govResult = null;
      state.searchMatchIds = null;
      loadBundleGraph().then(function () {
        if (state.activeConceptId) inspectConcept(state.activeConceptId);
        if (state.activeView === 'governance') runValidation();
      });
    });

    document.getElementById('theme-btn').addEventListener('click', function () {
      if (bridge.clearHostThemeOverrides) bridge.clearHostThemeOverrides();
      var dark = !document.documentElement.classList.contains('dark');
      document.documentElement.classList.toggle('dark', dark);
      syncThemeUI(dark);
    });

    ['exp-search', 'exp-filter-type', 'exp-filter-tag', 'exp-filter-status', 'exp-filter-trust', 'exp-exclude-deprecated']
      .forEach(function (id) {
        var el = document.getElementById(id);
        el.addEventListener(id === 'exp-search' ? 'input' : 'change', function () {
          state.searchMatchIds = null;
          applyExplorerFilters();
        });
      });

    document.getElementById('exp-layout-select').addEventListener('change', function (e) {
      if (state.graph) state.graph.setLayout(e.target.value);
    });
    document.getElementById('exp-zoom-in').addEventListener('click', function () { if (state.graph) state.graph.zoomIn(); });
    document.getElementById('exp-zoom-out').addEventListener('click', function () { if (state.graph) state.graph.zoomOut(); });
    document.getElementById('exp-fit-btn').addEventListener('click', function () { if (state.graph) state.graph.fit(); });
    document.getElementById('exp-reset-btn').addEventListener('click', function () {
      document.getElementById('exp-search').value = '';
      document.getElementById('exp-filter-type').value = '';
      document.getElementById('exp-filter-tag').value = '';
      document.getElementById('exp-filter-status').value = '';
      document.getElementById('exp-filter-trust').value = '';
      document.getElementById('exp-exclude-deprecated').checked = false;
      state.searchMatchIds = null;
      state.activeConceptId = null;
      state.activeConceptDetail = null;
      rawReqSeq++;
      document.getElementById('exp-log-overlay').hidden = true;
      document.getElementById('exp-detail-content').hidden = true;
      document.getElementById('exp-detail-empty').style.display = 'flex';
      document.getElementById('graph-hint').style.display = '';
      if (state.graph) state.graph.setActive(null);
      applyExplorerFilters();
      if (state.graph) state.graph.fit();
    });

    document.getElementById('exp-log-btn').addEventListener('click', function () {
      document.getElementById('exp-detail-empty').style.display = 'none';
      document.getElementById('exp-detail-content').hidden = true;
      var ov = document.getElementById('exp-log-overlay');
      ov.hidden = false;
      var logBody = document.getElementById('exp-log-body');
      logBody.innerHTML = state.logMarkdown
        ? md.render(state.logMarkdown, { idPrefix: 'log-' })
        : '<p class="muted-note">No update log (log.md) in this bundle.</p>';
      bindMarkdownLinks(logBody, '');
    });

    document.getElementById('exp-close-log').addEventListener('click', function () {
      document.getElementById('exp-log-overlay').hidden = true;
      if (state.activeConceptDetail) {
        document.getElementById('exp-detail-content').hidden = false;
      } else {
        document.getElementById('exp-detail-empty').style.display = 'flex';
      }
    });

    document.getElementById('detail-pin-btn').addEventListener('click', function () {
      var c = state.activeConceptDetail;
      if (!c) return;
      var summary = 'Focused OKF concept: ' + c.id + ' (' + c.type + ', trust_tier=' + c.trustTier +
        (c.status ? ', status=' + c.status : '') + '). ' + c.description;
      bridge.updateModelContext(summary)
        .then(function (res) {
          handleHostActionResult(res, 'Pinned ' + c.id + ' to model context.', 'Host declined model context update.');
        })
        .catch(function (err) { showToast(err.message, true); });
    });

    document.getElementById('detail-ask-btn').addEventListener('click', function () {
      var c = state.activeConceptDetail;
      if (!c) return;
      bridge.sendMessage('Explain OKF concept `' + c.id + '` and its dependencies.')
        .then(function (res) {
          handleHostActionResult(res, 'Sent prompt to conversation.', 'Host declined to send message.');
        })
        .catch(function (err) { showToast(err.message, true); });
    });

    document.getElementById('detail-assemble-btn').addEventListener('click', function () {
      if (!state.activeConceptId) return;
      document.getElementById('asm-id-input').value = state.activeConceptId;
      switchView('assembler');
      runAssemble();
    });

    document.getElementById('detail-raw-btn').addEventListener('click', function () {
      var drawer = document.getElementById('detail-raw-drawer');
      if (!drawer.hidden) {
        rawReqSeq++;
        drawer.hidden = true;
        return;
      }
      if (!state.activeConceptId) return;
      var uri = 'okf://concept/' + state.activeConceptId;
      document.getElementById('detail-raw-uri').textContent = uri;
      var cachedRaw = state.activeConceptDetail && state.activeConceptDetail.rawMarkdown;
      if (!bridge.hasCapability('serverResources')) {
        if (cachedRaw) {
          document.getElementById('detail-raw-code').textContent = cachedRaw;
          drawer.hidden = false;
        } else {
          showToast('Raw markdown unavailable on this host.', true);
        }
        return;
      }
      var reqId = ++rawReqSeq;
      bridge.readResource(uri)
        .then(function (res) {
          if (reqId !== rawReqSeq) return;
          var txt = (res && res.contents && res.contents[0] && res.contents[0].text) || cachedRaw || '';
          document.getElementById('detail-raw-code').textContent = txt;
          drawer.hidden = false;
        })
        .catch(function (err) {
          if (reqId !== rawReqSeq) return;
          if (cachedRaw) {
            document.getElementById('detail-raw-code').textContent = cachedRaw;
            drawer.hidden = false;
          } else {
            showToast(err.message, true);
          }
        });
    });

    document.getElementById('detail-raw-copy').addEventListener('click', function () {
      copyText(document.getElementById('detail-raw-code').textContent);
    });

    // Assembler bindings
    var depthSlider = document.getElementById('asm-depth');
    depthSlider.addEventListener('input', function () {
      document.getElementById('asm-depth-val').textContent = depthSlider.value;
    });
    var tokensRange = document.getElementById('asm-max-tokens-range');
    var tokensInput = document.getElementById('asm-max-tokens');
    tokensRange.addEventListener('input', function () { syncAssemblerMaxTokens(tokensRange.value); });
    tokensInput.addEventListener('change', function () { syncAssemblerMaxTokens(tokensInput.value); });

    document.querySelectorAll('#asm-encoding-group .seg-btn').forEach(function (b) {
      b.addEventListener('click', function () {
        state.asmEncoding = b.getAttribute('data-enc');
        setSegmentedActive('asm-encoding-group', 'data-enc', state.asmEncoding);
        var encLabel = document.getElementById('asm-encoding-label');
        if (encLabel) encLabel.textContent = state.asmEncoding;
      });
    });

    var charsRange = document.getElementById('asm-max-chars-range');
    var charsInput = document.getElementById('asm-max-chars');
    charsRange.addEventListener('input', function () { syncAssemblerMaxChars(charsRange.value); });
    charsInput.addEventListener('change', function () { syncAssemblerMaxChars(charsInput.value.trim()); });

    document.querySelectorAll('#asm-direction-group .seg-btn').forEach(function (b) {
      b.addEventListener('click', function () {
        state.asmDirection = b.getAttribute('data-dir');
        setSegmentedActive('asm-direction-group', 'data-dir', state.asmDirection);
      });
    });

    document.querySelectorAll('#asm-format-group .seg-btn').forEach(function (b) {
      b.addEventListener('click', function () {
        state.asmFormat = b.getAttribute('data-fmt');
        setSegmentedActive('asm-format-group', 'data-fmt', state.asmFormat);
      });
    });

    document.getElementById('asm-run-btn').addEventListener('click', runAssemble);
    document.getElementById('asm-copy-btn').addEventListener('click', function () {
      copyText(document.getElementById('asm-output-code').textContent);
    });
    document.getElementById('asm-ctx-btn').addEventListener('click', function () {
      if (!state.asmResult || !state.asmResult.context) return;
      bridge.updateModelContext(state.asmResult.context)
        .then(function (res) {
          handleHostActionResult(res, 'Sent assembled context to model.', 'Host declined model context update.');
        })
        .catch(function (err) { showToast(err.message, true); });
    });
    document.getElementById('asm-ask-btn').addEventListener('click', function () {
      var id = document.getElementById('asm-id-input').value.trim();
      if (!id) {
        showToast('Select a starting concept ID first.', true);
        return;
      }
      bridge.sendMessage('Analyze the assembled OKF context starting from `' + id + '`.')
        .then(function (res) {
          handleHostActionResult(res, 'Sent prompt to conversation.', 'Host declined to send message.');
        })
        .catch(function (err) { showToast(err.message, true); });
    });

    // Q&A bindings
    document.getElementById('qa-ask-btn').addEventListener('click', runAsk);
    document.getElementById('qa-query-input').addEventListener('keydown', function (e) {
      if (e.key === 'Enter') runAsk();
    });
    document.getElementById('qa-pin-btn').addEventListener('click', function () {
      if (!state.qaResult || !state.qaResult.answer) return;
      var seedLabel = state.qaResult.seedConcept ? ' (' + state.qaResult.seedConcept + ')' : '';
      bridge.updateModelContext('OKF Q&A' + seedLabel + ': ' + state.qaResult.answer)
        .then(function (res) {
          handleHostActionResult(res, 'Pinned Q&A grounding to model context.', 'Host declined model context update.');
        })
        .catch(function (err) { showToast(err.message, true); });
    });

    // Skill bindings
    document.getElementById('skill-generate-btn').addEventListener('click', runSkillExport);
    document.querySelectorAll('#skill-mode-group .seg-btn').forEach(function (b) {
      b.addEventListener('click', function () {
        state.skillMode = b.getAttribute('data-mode');
        setSegmentedActive('skill-mode-group', 'data-mode', state.skillMode);
        document.getElementById('skill-raw-wrap').hidden = state.skillMode !== 'raw';
        document.getElementById('skill-rendered-wrap').hidden = state.skillMode !== 'rendered';
      });
    });
    document.getElementById('skill-copy-btn').addEventListener('click', function () {
      copyText(document.getElementById('skill-raw-code').textContent);
    });

    // Governance bindings
    document.getElementById('gov-run-btn').addEventListener('click', runValidation);
    document.getElementById('gov-severity-filter').addEventListener('change', function () {
      if (state.govResult) renderGovernanceResult(state.govResult);
    });
  }

  function copyText(txt) {
    if (!txt) return;
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(txt)
        .then(function () { showToast('Copied to clipboard.'); })
        .catch(function () { showToast('Clipboard unavailable in sandbox.', true); });
    } else {
      showToast('Clipboard unavailable in sandbox.', true);
    }
  }

  function init() {
    state.graph = global.OKFGraph.create(
      document.getElementById('graph-canvas'),
      document.getElementById('graph-tooltip'),
      {
        esc: esc,
        onSelect: function (id) { inspectConcept(id); },
      }
    );

    bindUIEvents();
    syncThemeUI(document.documentElement.classList.contains('dark'));
    switchView(state.activeView, { deferNetwork: true });

    // Register all bridge handlers BEFORE calling connect()
    bridge.on('toolInput', handleToolInput);
    bridge.on('toolInputPartial', function () {
      if (!streamPendingActive) {
        streamPendingActive = true;
        setPending(true, 'Streaming tool input...');
      }
    });
    bridge.on('toolResult', handleToolResult);
    bridge.on('toolCancelled', function () {
      if (streamPendingActive) {
        streamPendingActive = false;
        setPending(false);
      }
      showToast('Tool execution cancelled.', true);
    });
    bridge.on('hostContextChanged', function () {
      syncThemeUI(document.documentElement.classList.contains('dark'));
    });

    bridge.connect().then(function () {
      applyCapabilityGating();
      syncThemeUI(document.documentElement.classList.contains('dark'));
      loadBundleGraph();
      if (state.activeView === 'governance' && !state.govResult) {
        runValidation();
      }
    }).catch(function (err) {
      showToast('Host bridge error: ' + err.message, true);
    });
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})(typeof window !== 'undefined' ? window : globalThis);
