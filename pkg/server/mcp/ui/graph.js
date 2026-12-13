(function (global) {
  'use strict';

  var SVG_NS = 'http://www.w3.org/2000/svg';

  var TYPE_COLORS = (global && global.__OKF_TYPE_COLORS__) || {
    'dataset': '#6d28d9',
    'bigquery dataset': '#6d28d9',
    'table': '#1d4ed8',
    'bigquery table': '#1d4ed8',
    'spanner table': '#1d4ed8',
    'postgres table': '#1d4ed8',
    'metric': '#047857',
    'reference': '#047857',
    'playbook': '#b45309',
    'attested computation': '#be185d',
    'attestation': '#be185d',
  };

  var DEFAULT_TYPE_COLOR = (global && global.__OKF_DEFAULT_TYPE_COLOR__) || '#475569';

  function typeColor(type) {
    if (!type) return DEFAULT_TYPE_COLOR;
    var lower = String(type).trim().toLowerCase();
    if (Object.prototype.hasOwnProperty.call(TYPE_COLORS, lower)) {
      return TYPE_COLORS[lower];
    }
    var keys = Object.keys(TYPE_COLORS);
    for (var i = 0; i < keys.length; i++) {
      var key = keys[i];
      var escapedKey = key.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
      if (new RegExp('(?:^|\\W)' + escapedKey + '(?:$|\\W)').test(lower)) {
        return TYPE_COLORS[key];
      }
    }
    return DEFAULT_TYPE_COLOR;
  }

  function svgEl(tag, attrs) {
    var el = document.createElementNS(SVG_NS, tag);
    if (attrs) {
      for (var k in attrs) {
        if (Object.prototype.hasOwnProperty.call(attrs, k)) {
          el.setAttribute(k, String(attrs[k]));
        }
      }
    }
    return el;
  }

  function createGraph(svgElement, tooltipElement, opts) {
    var options = opts || {};
    var nodes = [];
    var edges = [];
    var visibleMap = {};
    var positions = {};
    var degreeMap = {};
    var adj = {};
    var activeId = null;
    var currentLayout = 'cose';

    var viewBox = { x: -320, y: -240, w: 640, h: 480 };
    var dragging = false;
    var dragStart = { x: 0, y: 0, vx: 0, vy: 0 };

    function updateViewBox() {
      svgElement.setAttribute('viewBox', viewBox.x + ' ' + viewBox.y + ' ' + viewBox.w + ' ' + viewBox.h);
    }

    function computeLayouts(layoutName) {
      currentLayout = layoutName || currentLayout;
      var effectiveLayout = currentLayout;
      var visibleNodes = nodes.filter(function (n) { return visibleMap[n.id] !== false; });
      var count = visibleNodes.length;
      if (count === 0) return;

      // Guard large graphs against synchronous O(V^2 * iters) layout stalls.
      if (effectiveLayout === 'cose' && count > 120) {
        effectiveLayout = 'concentric';
      }

      if (effectiveLayout === 'grid') {
        var cols = Math.max(1, Math.ceil(Math.sqrt(count)));
        var spacing = 135;
        visibleNodes.forEach(function (n, idx) {
          var col = idx % cols;
          var row = Math.floor(idx / cols);
          positions[n.id] = {
            x: (col - (cols - 1) / 2) * spacing,
            y: (row - (Math.ceil(count / cols) - 1) / 2) * spacing,
          };
        });
        return;
      }

      if (effectiveLayout === 'circle') {
        var r = Math.max(120, count * 22);
        visibleNodes.forEach(function (n, idx) {
          var a = (2 * Math.PI * idx) / count - Math.PI / 2;
          positions[n.id] = { x: Math.cos(a) * r, y: Math.sin(a) * r };
        });
        return;
      }

      if (effectiveLayout === 'concentric') {
        var sorted = visibleNodes.slice().sort(function (a, b) {
          return (degreeMap[b.id] || 0) - (degreeMap[a.id] || 0);
        });
        var ring = 0;
        var idx = 0;
        while (idx < sorted.length) {
          var cap = ring === 0 ? 1 : ring * 6;
          var slice = sorted.slice(idx, idx + cap);
          var rad = ring * 115;
          slice.forEach(function (n, sIdx) {
            if (ring === 0) {
              positions[n.id] = { x: 0, y: 0 };
            } else {
              var ang = (2 * Math.PI * sIdx) / slice.length;
              positions[n.id] = { x: Math.cos(ang) * rad, y: Math.sin(ang) * rad };
            }
          });
          idx += cap;
          ring++;
        }
        return;
      }

      if (effectiveLayout === 'breadthfirst') {
        var visited = {};
        var layers = [];
        var inDegree = {};
        visibleNodes.forEach(function (n) { inDegree[n.id] = 0; });
        edges.forEach(function (e) {
          if (visibleMap[e.from] !== false && visibleMap[e.to] !== false) {
            inDegree[e.to] = (inDegree[e.to] || 0) + 1;
          }
        });
        var queue = visibleNodes
          .filter(function (n) { return (inDegree[n.id] || 0) === 0; })
          .map(function (n) { return n.id; });
        if (queue.length === 0) queue = [visibleNodes[0].id];

        while (Object.keys(visited).length < count) {
          var layer = [];
          var nextQ = [];
          queue.forEach(function (id) {
            if (visited[id]) return;
            visited[id] = true;
            layer.push(id);
            (adj[id] || []).forEach(function (nb) {
              if (!visited[nb] && visibleMap[nb] !== false) nextQ.push(nb);
            });
          });
          if (layer.length > 0) layers.push(layer);
          if (nextQ.length === 0) {
            for (var j = 0; j < visibleNodes.length; j++) {
              if (!visited[visibleNodes[j].id]) {
                nextQ.push(visibleNodes[j].id);
                break;
              }
            }
          }
          queue = nextQ;
        }

        layers.forEach(function (layerIds, lIdx) {
          var y = (lIdx - (layers.length - 1) / 2) * 120;
          layerIds.forEach(function (id, nIdx) {
            positions[id] = {
              x: (nIdx - (layerIds.length - 1) / 2) * 140,
              y: y,
            };
          });
        });
        return;
      }

      // Default 'cose' deterministic force-directed layout
      var initR = Math.max(100, count * 18);
      visibleNodes.forEach(function (n, idx) {
        var ang = (2 * Math.PI * idx) / count;
        positions[n.id] = { x: Math.cos(ang) * initR, y: Math.sin(ang) * initR };
      });
      var disp = {};
      var area = Math.max(200000, count * 28000);
      var k = Math.sqrt(area / Math.max(1, count));
      var iters = Math.min(80, 25 + count * 3);

      for (var step = 0; step < iters; step++) {
        visibleNodes.forEach(function (n) { disp[n.id] = { x: 0, y: 0 }; });
        for (var a = 0; a < visibleNodes.length; a++) {
          for (var b = a + 1; b < visibleNodes.length; b++) {
            var u = visibleNodes[a].id;
            var v = visibleNodes[b].id;
            var dx = positions[u].x - positions[v].x;
            var dy = positions[u].y - positions[v].y;
            var dist = Math.sqrt(dx * dx + dy * dy) || 0.01;
            var force = (k * k) / dist;
            var fx = (dx / dist) * force;
            var fy = (dy / dist) * force;
            disp[u].x += fx; disp[u].y += fy;
            disp[v].x -= fx; disp[v].y -= fy;
          }
        }
        edges.forEach(function (e) {
          if (visibleMap[e.from] === false || visibleMap[e.to] === false) return;
          if (!positions[e.from] || !positions[e.to]) return;
          var dx = positions[e.from].x - positions[e.to].x;
          var dy = positions[e.from].y - positions[e.to].y;
          var dist = Math.sqrt(dx * dx + dy * dy) || 0.01;
          var force = (dist * dist) / k;
          var fx = (dx / dist) * force;
          var fy = (dy / dist) * force;
          disp[e.from].x -= fx; disp[e.from].y -= fy;
          disp[e.to].x += fx; disp[e.to].y += fy;
        });
        var temp = (initR * 0.35) * (1 - step / iters);
        visibleNodes.forEach(function (n) {
          var d = disp[n.id];
          d.x -= positions[n.id].x * 0.05;
          d.y -= positions[n.id].y * 0.05;
          var mag = Math.sqrt(d.x * d.x + d.y * d.y) || 0.01;
          var stepLen = Math.min(mag, Math.max(2, temp));
          positions[n.id].x += (d.x / mag) * stepLen;
          positions[n.id].y += (d.y / mag) * stepLen;
        });
      }
    }

    function fit() {
      var visibleNodes = nodes.filter(function (n) { return visibleMap[n.id] !== false; });
      if (visibleNodes.length === 0) {
        viewBox = { x: -320, y: -240, w: 640, h: 480 };
        updateViewBox();
        return;
      }
      var minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
      visibleNodes.forEach(function (n) {
        var p = positions[n.id] || { x: 0, y: 0 };
        if (p.x < minX) minX = p.x;
        if (p.y < minY) minY = p.y;
        if (p.x > maxX) maxX = p.x;
        if (p.y > maxY) maxY = p.y;
      });
      var pad = 95;
      var w = Math.max(300, (maxX - minX) + pad * 2);
      var h = Math.max(240, (maxY - minY) + pad * 2);
      viewBox = { x: minX - pad, y: minY - pad, w: w, h: h };
      updateViewBox();
    }

    function positionTooltip(ev) {
      if (!tooltipElement) return;
      var rect = svgElement.getBoundingClientRect();
      var x = 14;
      var y = 42;
      if (ev && typeof ev.clientX === 'number' && typeof ev.clientY === 'number') {
        x = ev.clientX - rect.left + 12;
        y = ev.clientY - rect.top + 12;
      }
      var maxLeft = Math.max(8, rect.width - 248);
      var maxTop = Math.max(8, rect.height - 60);
      tooltipElement.style.left = Math.max(8, Math.min(maxLeft, x)) + 'px';
      tooltipElement.style.top = Math.max(8, Math.min(maxTop, y)) + 'px';
    }

    function selectNode(nodeId) {
      activeId = nodeId;
      render();
      if (options.onSelect) options.onSelect(nodeId);
    }

    function escapeFallback(str) {
      if (options.esc) return options.esc(str);
      return String(str == null ? '' : str)
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;')
        .replace(/'/g, '&#39;');
    }

    function render() {
      var shouldRestoreFocus = Boolean(
        activeId &&
        typeof document !== 'undefined' &&
        document.activeElement &&
        svgElement.contains(document.activeElement)
      );
      if (tooltipElement) tooltipElement.hidden = true;
      while (svgElement.firstChild) svgElement.removeChild(svgElement.firstChild);

      var defs = svgEl('defs');
      var marker = svgEl('marker', {
        id: 'okf-arrow',
        viewBox: '0 0 10 10',
        refX: '9',
        refY: '5',
        markerWidth: '6',
        markerHeight: '6',
        orient: 'auto-start-reverse',
      });
      marker.appendChild(svgEl('path', { d: 'M 0 1 L 10 5 L 0 9 z', fill: '#94a3b8' }));
      defs.appendChild(marker);
      svgElement.appendChild(defs);

      var neighborSet = {};
      if (activeId) {
        neighborSet[activeId] = true;
        (adj[activeId] || []).forEach(function (nb) { neighborSet[nb] = true; });
      }

      var edgeLayer = svgEl('g');
      edges.forEach(function (e) {
        if (visibleMap[e.from] === false || visibleMap[e.to] === false) return;
        var p1 = positions[e.from];
        var p2 = positions[e.to];
        if (!p1 || !p2) return;
        var dx = p2.x - p1.x;
        var dy = p2.y - p1.y;
        var dist = Math.sqrt(dx * dx + dy * dy) || 1;
        var r2 = 16 + Math.min(10, (degreeMap[e.to] || 0) * 2);
        var x2 = p2.x - (dx / dist) * r2;
        var y2 = p2.y - (dy / dist) * r2;
        var highlighted = activeId && (e.from === activeId || e.to === activeId);
        var dimmed = activeId && !highlighted;
        edgeLayer.appendChild(svgEl('line', {
          x1: p1.x,
          y1: p1.y,
          x2: x2,
          y2: y2,
          stroke: highlighted ? '#2563eb' : '#94a3b8',
          'stroke-width': highlighted ? '2.2' : '1.3',
          'stroke-opacity': dimmed ? '0.2' : '0.75',
          'marker-end': 'url(#okf-arrow)',
        }));
      });
      svgElement.appendChild(edgeLayer);

      var nodeLayer = svgEl('g');
      nodes.forEach(function (n) {
        if (visibleMap[n.id] === false) return;
        var p = positions[n.id] || { x: 0, y: 0 };
        var r = 14 + Math.min(10, (degreeMap[n.id] || 0) * 2);
        var color = typeColor(n.type);
        var isSel = activeId === n.id;
        var isDim = activeId && !neighborSet[n.id];

        var g = svgEl('g', {
          transform: 'translate(' + p.x + ',' + p.y + ')',
          opacity: isDim ? '0.28' : '1',
          style: 'cursor:pointer',
          tabindex: '0',
          role: 'button',
          'aria-label': (n.title || n.id) + ' (' + (n.type || 'Concept') + ')',
        });

        var circle = svgEl('circle', {
          r: r,
          fill: color,
          stroke: isSel ? 'var(--text, #0f172a)' : (n.stale ? '#ef4444' : 'var(--surface, #ffffff)'),
          'stroke-width': isSel ? '3' : '2',
        });
        if (String(n.status || '').toLowerCase() === 'deprecated') {
          circle.setAttribute('stroke-dasharray', '4 2');
        }
        g.appendChild(circle);

        var label = svgEl('text', {
          y: r + 13,
          'text-anchor': 'middle',
          fill: 'currentColor',
          'font-size': '10',
          'font-weight': isSel ? '700' : '500',
        });
        var titleStr = n.title || n.id;
        label.textContent = titleStr.length > 22 ? titleStr.slice(0, 20) + '…' : titleStr;
        g.appendChild(label);

        g.addEventListener('click', function (ev) {
          ev.stopPropagation();
          selectNode(n.id);
        });

        g.addEventListener('keydown', function (ev) {
          if (ev.key === 'Enter' || ev.key === ' ') {
            ev.preventDefault();
            ev.stopPropagation();
            selectNode(n.id);
          }
        });

        g.addEventListener('mouseenter', function (ev) {
          if (!tooltipElement) return;
          tooltipElement.hidden = false;
          tooltipElement.innerHTML = '<strong>' + escapeFallback(n.title || n.id) +
            '</strong><div>' + escapeFallback(n.type || '') + ' · ' +
            escapeFallback(n.trust_tier || 'unverified') + '</div>';
          positionTooltip(ev);
        });

        g.addEventListener('mousemove', positionTooltip);

        g.addEventListener('mouseleave', function () {
          if (tooltipElement) tooltipElement.hidden = true;
        });

        if (isSel && shouldRestoreFocus) {
          g._restoreFocus = true;
        }
        nodeLayer.appendChild(g);
      });
      svgElement.appendChild(nodeLayer);
      if (shouldRestoreFocus) {
        var nodesEls = nodeLayer.childNodes;
        for (var k = 0; k < nodesEls.length; k++) {
          if (nodesEls[k]._restoreFocus && typeof nodesEls[k].focus === 'function') {
            nodesEls[k].focus();
            break;
          }
        }
      }
      updateViewBox();
    }

    svgElement.addEventListener('mousedown', function (ev) {
      if (ev.target !== svgElement) return;
      dragging = true;
      dragStart = { x: ev.clientX, y: ev.clientY, vx: viewBox.x, vy: viewBox.y };
    });

    global.addEventListener('mousemove', function (ev) {
      if (!dragging) return;
      var rect = svgElement.getBoundingClientRect();
      if (!rect.width || !rect.height) return;
      var scaleX = viewBox.w / rect.width;
      var scaleY = viewBox.h / rect.height;
      viewBox.x = dragStart.vx - (ev.clientX - dragStart.x) * scaleX;
      viewBox.y = dragStart.vy - (ev.clientY - dragStart.y) * scaleY;
      updateViewBox();
    });

    global.addEventListener('mouseup', function () {
      dragging = false;
    });

    svgElement.addEventListener('wheel', function (ev) {
      ev.preventDefault();
      var factor = ev.deltaY > 0 ? 1.12 : 0.89;
      zoom(factor);
    }, { passive: false });

    function zoom(factor) {
      var cx = viewBox.x + viewBox.w / 2;
      var cy = viewBox.y + viewBox.h / 2;
      viewBox.w = Math.max(180, Math.min(3200, viewBox.w * factor));
      viewBox.h = Math.max(140, Math.min(2400, viewBox.h * factor));
      viewBox.x = cx - viewBox.w / 2;
      viewBox.y = cy - viewBox.h / 2;
      updateViewBox();
    }

    return {
      setData: function (newNodes, newEdges, layoutName) {
        nodes = newNodes || [];
        edges = newEdges || [];
        visibleMap = {};
        degreeMap = {};
        adj = {};
        nodes.forEach(function (n) {
          visibleMap[n.id] = true;
          adj[n.id] = [];
        });
        edges.forEach(function (e) {
          degreeMap[e.from] = (degreeMap[e.from] || 0) + 1;
          degreeMap[e.to] = (degreeMap[e.to] || 0) + 1;
          if (!adj[e.from]) adj[e.from] = [];
          if (!adj[e.to]) adj[e.to] = [];
          adj[e.from].push(e.to);
          adj[e.to].push(e.from);
        });
        computeLayouts(layoutName || currentLayout);
        fit();
        render();
      },
      setVisibleIds: function (idSet) {
        nodes.forEach(function (n) {
          visibleMap[n.id] = idSet
            ? Boolean(Object.prototype.hasOwnProperty.call(idSet, n.id) && idSet[n.id])
            : true;
        });
        if (activeId && visibleMap[activeId] === false) {
          activeId = null;
        }
        render();
      },
      setLayout: function (layoutName) {
        computeLayouts(layoutName);
        fit();
        render();
      },
      setActive: function (id) {
        activeId = id || null;
        render();
      },
      zoomIn: function () { zoom(0.82); },
      zoomOut: function () { zoom(1.22); },
      fit: fit,
      typeColor: typeColor,
    };
  }

  global.OKFGraph = {
    create: createGraph,
    typeColor: typeColor,
  };

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = global.OKFGraph;
  }
})(typeof window !== 'undefined' ? window : globalThis);
