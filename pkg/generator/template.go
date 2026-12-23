// Package generator compiles an OKF bundle into an interactive static web application.
package generator

// HTMLTemplate is the single-page HTML, CSS, and JS application template for rendering
// the interactive documentation catalog. It follows the OKF viz.html design pattern from
// https://github.com/open-knowledge-format/open-knowledge-format —
// using Cytoscape.js for graph rendering as the primary navigation interface, a sidebar
// for list-based navigation, and a right-hand detail panel for concept content.
const HTMLTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>{{.Title}} — OKF Documentation</title>

    {{.JSONLD}}

    <!-- Google Fonts -->
    <link rel="preconnect" href="https://fonts.googleapis.com">
    <link rel="preconnect" href="https://fonts.gstatic.com" crossorigin>
    <link href="https://fonts.googleapis.com/css2?family=Inter:wght@300;400;500;600;700&family=Fira+Code:wght@400;500&display=swap" rel="stylesheet">

    <!-- Cytoscape.js — graph rendering -->
    <script src="https://cdn.jsdelivr.net/npm/cytoscape@3.28.1/dist/cytoscape.min.js"></script>
    <!-- marked.js — markdown rendering (SRI-pinned) -->
    <script src="https://cdn.jsdelivr.net/npm/marked@4.3.0/marked.min.js"
            integrity="sha256-xoB1Zy2Xbkd3OQVguqESGUhVvUQEsTZH2khVquH5Ngw="
            crossorigin="anonymous"></script>
    <!-- DOMPurify — HTML sanitization for rendered markdown (SRI-pinned) -->
    <script src="https://cdn.jsdelivr.net/npm/dompurify@3.2.4/dist/purify.min.js"
            integrity="sha256-jrQbZYgx+rF1+tm80A/LLYTg7TolpVBT1OzUREuLQ6A="
            crossorigin="anonymous"></script>

    <style>
        /* ── Reset & Box Model ──────────────────────────────────── */
        * { box-sizing: border-box; margin: 0; padding: 0; }

        /* ── Design Tokens (shared from pkg/uitokens) ───────────── */
        {{.TokensCSS}}

        :root {
            --sidebar-w: 260px;

            --focus-ring-color:  var(--accent);
            --focus-ring-width:  2px;
            --focus-ring-offset: 2px;
        }

        html.dark {
            --focus-ring-color:  var(--accent);
            --focus-ring-width:  2px;
            --focus-ring-offset: 2px;
        }

        /* ── Base ───────────────────────────────────────────────── */
        body {
            font-family: 'Inter', -apple-system, BlinkMacSystemFont, "Segoe UI", system-ui, sans-serif;
            font-size: 14px;
            color: var(--text);
            background: var(--bg);
            display: flex;
            flex-direction: column;
            height: 100vh;
            overflow: hidden;
        }

        select.ctrl-select:focus-visible,
        button.ctrl-btn:focus-visible,
        button.icon-btn:focus-visible,
        input#search:focus-visible,
        select#filter-type:focus-visible,
        .nav-item:focus-visible,
        button.log-btn:focus-visible,
        button.close-log:focus-visible,
        #detail-backlinks a:focus-visible,
        .markdown-body pre:focus-visible,
        #graph:focus-visible {
            outline: var(--focus-ring-width) solid var(--focus-ring-color);
            outline-offset: var(--focus-ring-offset);
        }

        #graph:focus-visible {
            outline-offset: -2px;
        }

        .sr-only {
            position: absolute;
            width: 1px;
            height: 1px;
            padding: 0;
            margin: -1px;
            overflow: hidden;
            clip: rect(0, 0, 0, 0);
            white-space: nowrap;
            border: 0;
        }

        /* ── Header ─────────────────────────────────────────────── */
        header {
            display: flex;
            align-items: center;
            gap: 10px;
            padding: 8px 16px;
            background: var(--surface);
            border-bottom: 1px solid var(--border);
            flex-shrink: 0;
            box-shadow: var(--shadow);
            z-index: 10;
        }

        .logo-badge {
            background: linear-gradient(135deg, var(--c-table), var(--c-dataset));
            color: var(--c-chip-fg);
            font-weight: 700;
            font-size: 11px;
            letter-spacing: 0.06em;
            padding: 3px 8px;
            border-radius: var(--radius);
            flex-shrink: 0;
        }

        .bundle-name {
            font-size: 15px;
            font-weight: 600;
            color: var(--text);
            white-space: nowrap;
            overflow: hidden;
            text-overflow: ellipsis;
            max-width: 200px;
        }

        .header-spacer { flex: 1; }

        .header-controls {
            display: flex;
            align-items: center;
            gap: 8px;
        }

        .ctrl-label {
            font-size: 12px;
            color: var(--muted);
            white-space: nowrap;
        }

        select.ctrl-select,
        button.ctrl-btn {
            font-family: inherit;
            font-size: 12px;
            padding: 4px 8px;
            border: 1px solid var(--border);
            border-radius: var(--radius);
            background: var(--surface);
            color: var(--text);
            cursor: pointer;
            transition: border-color 0.15s, background 0.15s;
        }

        select.ctrl-select:hover,
        button.ctrl-btn:hover {
            border-color: var(--accent);
            background: var(--accent-bg);
        }

        select.ctrl-select:focus,
        button.ctrl-btn:focus {
            border-color: var(--accent);
            background: var(--accent-bg);
        }

        button.icon-btn {
            background: none;
            border: 1px solid var(--border);
            color: var(--muted);
            cursor: pointer;
            padding: 5px;
            border-radius: var(--radius);
            display: flex;
            align-items: center;
            justify-content: center;
            transition: background 0.15s, color 0.15s, border-color 0.15s;
        }

        button.icon-btn:hover {
            background: var(--accent-bg);
            color: var(--accent);
            border-color: var(--accent);
        }

        button.icon-btn.menu-btn {
            display: none;
        }

        .sidebar-backdrop {
            display: none;
        }

        /* ── App Shell ──────────────────────────────────────────── */
        .app {
            display: flex;
            flex: 1;
            overflow: hidden;
        }

        /* ── Sidebar ────────────────────────────────────────────── */
        aside {
            width: var(--sidebar-w);
            flex-shrink: 0;
            background: var(--surface);
            border-right: 1px solid var(--border);
            display: flex;
            flex-direction: column;
            overflow: hidden;
        }

        .sidebar-top {
            padding: 10px;
            border-bottom: 1px solid var(--border);
            display: flex;
            flex-direction: column;
            gap: 6px;
        }

        /* Search */
        .search-wrap { position: relative; }

        .search-icon {
            position: absolute;
            left: 8px;
            top: 50%;
            transform: translateY(-50%);
            color: var(--muted);
            pointer-events: none;
        }

        input#search {
            width: 100%;
            padding: 5px 8px 5px 28px;
            border: 1px solid var(--border);
            border-radius: var(--radius);
            background: var(--bg);
            color: var(--text);
            font-family: inherit;
            font-size: 13px;
            transition: border-color 0.15s;
        }

        input#search:focus {
            border-color: var(--accent);
        }

        /* Type filter */
        select#filter-type {
            width: 100%;
            padding: 4px 8px;
            border: 1px solid var(--border);
            border-radius: var(--radius);
            background: var(--bg);
            color: var(--text);
            font-family: inherit;
            font-size: 12px;
            cursor: pointer;
            transition: border-color 0.15s;
        }

        select#filter-type:focus {
            border-color: var(--accent);
        }

        /* Nav tree */
        nav#nav-tree {
            flex: 1;
            overflow-y: auto;
            padding: 8px;
        }

        .nav-group-title {
            display: flex;
            align-items: center;
            gap: 6px;
            font-size: 11px;
            font-weight: 700;
            text-transform: uppercase;
            letter-spacing: 0.06em;
            color: var(--muted);
            padding: 8px 4px 4px;
        }

        .nav-dot {
            width: 7px;
            height: 7px;
            border-radius: 50%;
            flex-shrink: 0;
        }

        .nav-list { list-style: none; margin-bottom: 4px; }

        button.nav-item,
        .nav-item {
            display: flex;
            align-items: center;
            gap: 6px;
            width: 100%;
            padding: 4px 6px;
            background: none;
            border: none;
            border-radius: var(--radius);
            cursor: pointer;
            color: var(--muted);
            font: inherit;
            font-size: 13px;
            text-align: left;
            transition: background 0.1s, color 0.1s;
            user-select: none;
        }

        .nav-item:hover { background: var(--bg); color: var(--text); }

        .nav-item:focus-visible {
            outline-offset: -2px;
        }

        .nav-item.active {
            background: var(--accent-bg);
            color: var(--accent);
            font-weight: 500;
        }

        .nav-item-label {
            flex: 1;
            overflow: hidden;
            text-overflow: ellipsis;
            white-space: nowrap;
        }

        .nav-tag {
            font-size: 10px;
            background: var(--neutral-bg);
            color: var(--neutral);
            border: 1px solid var(--neutral-border);
            border-radius: 10px;
            padding: 1px 5px;
            flex-shrink: 0;
        }

        .nav-empty {
            color: var(--muted);
            font-size: 12px;
            text-align: center;
            padding: 16px 8px;
        }

        /* Sidebar footer — log button */
        .sidebar-footer {
            padding: 8px 10px;
            border-top: 1px solid var(--border);
        }

        button.log-btn {
            width: 100%;
            display: flex;
            align-items: center;
            gap: 6px;
            padding: 6px 8px;
            background: none;
            border: 1px solid var(--border);
            border-radius: var(--radius);
            color: var(--muted);
            font-family: inherit;
            font-size: 12px;
            cursor: pointer;
            transition: background 0.15s, color 0.15s, border-color 0.15s;
        }

        button.log-btn:hover {
            background: var(--accent-bg);
            color: var(--accent);
            border-color: var(--accent);
        }

        /* ── Main (Graph + Detail) ──────────────────────────────── */
        .main {
            flex: 1;
            display: flex;
            overflow: hidden;
            min-width: 0;
        }

        /* ── Graph ──────────────────────────────────────────────── */
        #graph {
            flex: 1 1 60%;
            background: var(--bg);
            border-right: 1px solid var(--border);
            position: relative;
            min-width: 0;
        }

        .graph-hint {
            position: absolute;
            bottom: 12px;
            left: 50%;
            transform: translateX(-50%);
            font-size: 11px;
            color: var(--muted);
            background: var(--surface);
            border: 1px solid var(--border);
            padding: 4px 12px;
            border-radius: 20px;
            pointer-events: none;
            white-space: nowrap;
            box-shadow: var(--shadow);
        }

        /* ── Detail Panel ───────────────────────────────────────── */
        #detail {
            flex: 0 0 40%;
            overflow-y: auto;
            background: var(--surface);
            min-width: 280px;
        }

        #detail-empty {
            display: flex;
            flex-direction: column;
            align-items: center;
            justify-content: center;
            height: 100%;
            gap: 12px;
            padding: 2rem;
            text-align: center;
            color: var(--muted);
        }

        #detail-empty .empty-icon { font-size: 2.5rem; }
        #detail-empty p { font-size: 13px; line-height: 1.55; }

        /* Log overlay inside detail panel */
        #log-overlay {
            display: none;
            padding: 20px 24px;
        }

        .log-overlay-header {
            display: flex;
            align-items: center;
            gap: 8px;
            margin-bottom: 14px;
        }

        .log-overlay-header h2 {
            font-size: 14px;
            font-weight: 600;
            flex: 1;
        }

        button.close-log {
            background: none;
            border: none;
            cursor: pointer;
            color: var(--muted);
            font-size: 20px;
            line-height: 1;
            padding: 0;
            display: flex;
            align-items: center;
        }

        button.close-log:hover { color: var(--text); }

        /* Concept article */
        article#detail-content {
            padding: 20px 24px;
        }

        /* ── Detail: Type chip + Header ─────────────────────────── */
        .detail-header { margin-bottom: 12px; }

        .type-chip {
            display: inline-block;
            padding: 2px 8px;
            border-radius: 10px;
            font-size: 11px;
            font-weight: 600;
            color: var(--c-chip-fg);
            background: var(--c-default);
            text-transform: uppercase;
            letter-spacing: 0.5px;
            margin-bottom: 6px;
        }

        .detail-header h1 {
            font-size: 18px;
            font-weight: 600;
            line-height: 1.3;
            color: var(--text);
            margin-bottom: 3px;
        }

        .detail-id {
            font-family: 'Fira Code', ui-monospace, monospace;
            font-size: 11px;
            color: var(--muted);
        }

        /* ── Frontmatter dl — viz.html style ────────────────────── */
        dl.frontmatter {
            display: grid;
            grid-template-columns: 90px 1fr;
            row-gap: 5px;
            column-gap: 12px;
            margin: 10px 0 14px;
            font-size: 13px;
        }

        dl.frontmatter dt {
            color: var(--muted);
            font-weight: 500;
            align-self: start;
            padding-top: 1px;
        }

        dl.frontmatter dd { margin: 0; word-break: break-word; }

        dl.frontmatter a {
            color: var(--accent);
            word-break: break-all;
            font-size: 12px;
            font-family: 'Fira Code', ui-monospace, monospace;
        }

        .tag {
            display: inline-block;
            padding: 1px 6px;
            margin: 0 4px 3px 0;
            border-radius: 4px;
            background: var(--code-bg);
            color: var(--muted);
            font-size: 11px;
            border: 1px solid var(--border);
        }

        hr { border: none; border-top: 1px solid var(--border); margin: 14px 0; }

        /* ── Markdown Body ──────────────────────────────────────── */
        .markdown-body {
            font-size: 13px;
            line-height: 1.6;
            color: var(--text);
        }

        .markdown-body h1 { font-size: 16px; margin: 18px 0 6px; padding-bottom: 4px; border-bottom: 1px solid var(--border); }
        .markdown-body h2 { font-size: 14px; margin: 14px 0 4px; font-weight: 600; }
        .markdown-body h3 { font-size: 13px; margin: 12px 0 4px; font-weight: 600; }
        .markdown-body p  { margin: 6px 0; }

        .markdown-body a { color: var(--accent); }
        .markdown-body a.internal { cursor: pointer; text-decoration: underline; }

        .markdown-body code {
            background: var(--code-bg);
            padding: 1px 4px;
            border-radius: 3px;
            font-size: 12px;
            font-family: 'Fira Code', ui-monospace, monospace;
            border: 1px solid var(--border);
        }

        .markdown-body pre {
            background: var(--code-bg);
            padding: 10px 12px;
            border-radius: var(--radius);
            overflow-x: auto;
            font-size: 12px;
            border: 1px solid var(--border);
            margin: 8px 0;
        }

        .markdown-body pre code { background: transparent; border: none; padding: 0; }

        .markdown-body ul, .markdown-body ol { padding-left: 22px; margin: 6px 0; }
        .markdown-body li { margin: 2px 0; }

        .markdown-body blockquote {
            border-left: 3px solid var(--accent);
            padding-left: 10px;
            color: var(--muted);
            margin: 8px 0;
            font-style: italic;
        }

        .markdown-body blockquote.alert {
            font-style: normal;
            padding: 8px 12px;
            border-radius: 0 var(--radius) var(--radius) 0;
        }

        .markdown-body blockquote.alert-note      { border-left-color: #3b82f6; background: rgba(59,130,246,0.06); }
        .markdown-body blockquote.alert-tip       { border-left-color: #10b981; background: rgba(16,185,129,0.06); }
        .markdown-body blockquote.alert-important { border-left-color: #8b5cf6; background: rgba(139,92,246,0.06); }
        .markdown-body blockquote.alert-warning   { border-left-color: #f59e0b; background: rgba(245,158,11,0.06); }
        .markdown-body blockquote.alert-caution   { border-left-color: #ef4444; background: rgba(239,68,68,0.06); }

        .markdown-body table { border-collapse: collapse; margin: 8px 0; width: 100%; }
        .markdown-body th, .markdown-body td { border: 1px solid var(--border); padding: 4px 8px; font-size: 12px; }
        .markdown-body th { background: var(--code-bg); font-weight: 600; }

        /* ── Backlinks — viz.html "Cited by" ────────────────────── */
        #detail-backlinks {
            margin-top: 18px;
            padding-top: 14px;
            border-top: 1px solid var(--border);
        }

        #detail-backlinks h2 {
            font-size: 11px;
            font-weight: 700;
            text-transform: uppercase;
            letter-spacing: 0.06em;
            color: var(--muted);
            margin-bottom: 8px;
        }

        #detail-backlinks ul { list-style: none; display: flex; flex-direction: column; gap: 4px; }

        #detail-backlinks a {
            color: var(--accent);
            font-size: 13px;
            cursor: pointer;
            text-decoration: none;
        }

        #detail-backlinks a:hover { text-decoration: underline; }

        /* ── Citations ──────────────────────────────────────────── */
        .citations-section {
            margin-top: 16px;
            padding-top: 14px;
            border-top: 1px solid var(--border);
        }

        .citations-section h2 {
            font-size: 11px;
            font-weight: 700;
            text-transform: uppercase;
            letter-spacing: 0.06em;
            color: var(--muted);
            margin-bottom: 8px;
        }

        .citation-card {
            display: flex;
            gap: 8px;
            padding: 8px 10px;
            border: 1px solid var(--border);
            border-radius: var(--radius);
            margin-bottom: 6px;
            font-size: 12px;
            background: var(--bg);
        }

        .citation-num { font-weight: 700; color: var(--accent); flex-shrink: 0; }
        .citation-card a { color: var(--accent); }
        .citation-host { color: var(--muted); font-family: 'Fira Code', monospace; font-size: 11px; }

        /* ── Trust Signals (OKF v0.2) ───────────────────────────── */
        .trust-section {
            margin: 10px 0;
            padding: 10px;
            background: var(--bg);
            border: 1px solid var(--border);
            border-radius: var(--radius);
            font-size: 12px;
            display: flex;
            flex-direction: column;
            gap: 8px;
        }

        .trust-badges-row {
            display: flex;
            flex-wrap: wrap;
            gap: 6px;
            align-items: center;
        }

        .trust-badge {
            display: inline-flex;
            align-items: center;
            gap: 4px;
            padding: 2px 7px;
            border-radius: 12px;
            font-size: 11px;
            font-weight: 600;
            text-transform: capitalize;
        }

        .attestation-card {
            background: var(--code-bg);
            border: 1px dashed var(--accent);
            border-radius: var(--radius);
            padding: 8px 10px;
            font-size: 11px;
        }

        .attestation-card pre {
            margin-top: 4px;
            font-family: 'Fira Code', monospace;
            white-space: pre-wrap;
            word-break: break-all;
            background: transparent;
            border: none;
            padding: 0;
        }

        /* ── Scrollbar ──────────────────────────────────────────── */
        ::-webkit-scrollbar { width: 5px; height: 5px; }
        ::-webkit-scrollbar-track { background: transparent; }
        ::-webkit-scrollbar-thumb { background: var(--border); border-radius: 3px; }
        ::-webkit-scrollbar-thumb:hover { background: var(--muted); }

        /* ── Responsive ─────────────────────────────────────────── */
        @media (max-width: 900px) {
            :root { --sidebar-w: 200px; }
            .bundle-name { max-width: 140px; }
        }

        @media (max-width: 680px) {
            body {
                height: auto;
                min-height: 100vh;
                overflow-y: auto;
                overflow-x: hidden;
            }

            header {
                flex-wrap: wrap;
                padding: 8px 10px;
                gap: 6px;
            }

            .bundle-name {
                flex: 1;
                min-width: 0;
                max-width: none;
            }

            .header-spacer {
                display: none;
            }

            .header-controls {
                flex-wrap: wrap;
                width: 100%;
                gap: 6px;
            }

            button.icon-btn.menu-btn {
                display: flex;
            }

            .app {
                overflow: visible;
            }

            aside#sidebar {
                position: fixed;
                top: 0;
                left: 0;
                bottom: 0;
                width: min(280px, 85vw);
                max-width: 100vw;
                z-index: 30;
                transform: translateX(-100%);
                visibility: hidden;
                transition: transform 0.2s ease, visibility 0s linear 0.2s;
                box-shadow: 2px 0 12px rgba(0, 0, 0, 0.2);
            }

            aside#sidebar.sidebar-open {
                transform: translateX(0);
                visibility: visible;
                transition: transform 0.2s ease, visibility 0s linear 0s;
            }

            .sidebar-backdrop {
                display: block;
                position: fixed;
                inset: 0;
                background: rgba(15, 23, 42, 0.45);
                z-index: 20;
            }

            .sidebar-backdrop[hidden] {
                display: none;
            }

            .main {
                flex-direction: column;
                overflow: visible;
            }

            #graph {
                flex: none;
                width: 100%;
                height: 42vh;
                min-height: 240px;
                border-right: none;
                border-bottom: 1px solid var(--border);
            }

            #detail {
                flex: none;
                min-width: 0;
                width: 100%;
                overflow-y: visible;
            }
        }
    </style>
</head>
<body>

<!-- ── Header ─────────────────────────────────────────────────── -->
<header>
    <button id="menu-btn" type="button" class="icon-btn menu-btn" aria-controls="sidebar" aria-expanded="false" aria-label="Toggle navigation" title="Toggle navigation">
        <svg xmlns="http://www.w3.org/2000/svg" width="15" height="15" viewBox="0 0 24 24"
             fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
            <line x1="3" y1="6" x2="21" y2="6"/>
            <line x1="3" y1="12" x2="21" y2="12"/>
            <line x1="3" y1="18" x2="21" y2="18"/>
        </svg>
    </button>
    <div class="logo-badge">OKF</div>
    <strong class="bundle-name" id="bundle-name"></strong>
    <div class="header-spacer"></div>
    <div class="header-controls">
        <label class="ctrl-label" for="layout-select">Layout</label>
        <select class="ctrl-select" id="layout-select" title="Graph layout algorithm">
            <option value="cose">Force</option>
            <option value="concentric">Concentric</option>
            <option value="breadthfirst">Breadth-first</option>
            <option value="circle">Circle</option>
            <option value="grid">Grid</option>
        </select>
        <button type="button" class="ctrl-btn" id="reset-btn">Reset view</button>
        <button type="button" class="icon-btn" id="theme-btn" title="Toggle dark/light mode" aria-label="Toggle theme" aria-pressed="false">
            <svg id="sun-icon" xmlns="http://www.w3.org/2000/svg" width="15" height="15" viewBox="0 0 24 24"
                 fill="none" stroke="currentColor" stroke-width="2" style="display:none">
                <circle cx="12" cy="12" r="4"/>
                <path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/>
            </svg>
            <svg id="moon-icon" xmlns="http://www.w3.org/2000/svg" width="15" height="15" viewBox="0 0 24 24"
                 fill="none" stroke="currentColor" stroke-width="2">
                <path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/>
            </svg>
        </button>
    </div>
</header>

<!-- ── App ────────────────────────────────────────────────────── -->
<div class="app">

    <div id="sidebar-backdrop" class="sidebar-backdrop" hidden></div>

    <!-- ── Sidebar ────────────────────────────────────────────── -->
    <aside id="sidebar" aria-label="Concept navigation">
        <div class="sidebar-top">
            <div class="search-wrap">
                <svg class="search-icon" xmlns="http://www.w3.org/2000/svg" width="13" height="13"
                     viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
                    <circle cx="11" cy="11" r="8"/>
                    <path d="m21 21-4.35-4.35"/>
                </svg>
                <input id="search" type="search" placeholder="Search concepts…" aria-label="Search concepts" autocomplete="off">
            </div>
            <select id="filter-type" title="Filter by concept type" aria-label="Filter by concept type">
                <option value="">All types</option>
            </select>
        </div>
        <nav id="nav-tree" aria-label="Concepts"></nav>
        <div class="sidebar-footer">
            <button class="log-btn" id="log-btn">
                <svg xmlns="http://www.w3.org/2000/svg" width="13" height="13" viewBox="0 0 24 24"
                     fill="none" stroke="currentColor" stroke-width="2">
                    <path d="M12 8v4l3 3"/><circle cx="12" cy="12" r="10"/>
                </svg>
                Update Log
            </button>
        </div>
    </aside>

    <!-- ── Main ───────────────────────────────────────────────── -->
    <main class="main">

        <!-- Graph canvas -->
        <div id="graph" role="region" aria-label="Concept relationship graph" tabindex="0" aria-describedby="graph-hint">
            <div class="graph-hint" id="graph-hint">Click a node or use Arrow keys and Enter to inspect</div>
            <div id="graph-status" class="sr-only" aria-live="polite" aria-atomic="true"></div>
        </div>

        <!-- Detail panel -->
        <section id="detail">

            <!-- Empty state -->
            <div id="detail-empty">
                <span class="empty-icon">📊</span>
                <p>Click a node in the graph<br>or select a concept from the sidebar.</p>
            </div>

            <!-- Log overlay -->
            <div id="log-overlay">
                <div class="log-overlay-header">
                    <svg xmlns="http://www.w3.org/2000/svg" width="14" height="14" viewBox="0 0 24 24"
                         fill="none" stroke="currentColor" stroke-width="2">
                        <path d="M12 8v4l3 3"/><circle cx="12" cy="12" r="10"/>
                    </svg>
                    <h2>Update Log</h2>
                    <button type="button" class="close-log" id="close-log" title="Close" aria-label="Close update log">&times;</button>
                </div>
                <div class="markdown-body" id="log-body"></div>
            </div>

            <!-- Concept article -->
            <article id="detail-content" hidden>
                <div class="detail-header">
                    <span class="type-chip" id="detail-type"></span>
                    <h1 id="detail-title"></h1>
                    <div class="detail-id" id="detail-id"></div>
                </div>

                <dl class="frontmatter">
                    <dt>Description</dt><dd id="detail-description"></dd>
                    <dt>Resource</dt>  <dd id="detail-resource"></dd>
                    <dt>Tags</dt>      <dd id="detail-tags"></dd>
                </dl>

                <div id="detail-trust"></div>

                <hr>

                <div class="markdown-body" id="detail-body"></div>

                <section id="detail-backlinks" hidden>
                    <h2>Cited by</h2>
                    <ul id="backlinks-list"></ul>
                </section>

                <div id="detail-citations"></div>
            </article>

        </section>
    </main>
</div>

<!-- Bundle data (injected by okf doc) -->
<script id="okf-bundle-data" type="application/json">{{.BundleJSON}}</script>

<!-- App logic -->
<script>
'use strict';

/* ═══════════════════════════════════════════════════════════════
   Data
═══════════════════════════════════════════════════════════════ */
const bundle   = JSON.parse(document.getElementById('okf-bundle-data').textContent);
const concepts = bundle.concepts || {};
const links    = bundle.links    || [];

/* ═══════════════════════════════════════════════════════════════
   Helpers
═══════════════════════════════════════════════════════════════ */

/** XSS-safe HTML encoder for user-controlled strings placed in HTML text or attributes. */
function esc(s) {
    if (s == null) return '';
    return String(s)
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;')
        .replace(/'/g, '&#39;');
}

/** Restrict dynamic CSS class name suffixes to safe [a-z0-9_-] characters. */
function safeClassToken(s) {
    return String(s || '').toLowerCase().replace(/[^a-z0-9_-]/g, '');
}

/**
 * Allowlist URI validator for href/src attributes.
 * Permits only http:, https:, mailto:, fragment #, or relative paths.
 * Rejects javascript:, data:, vbscript:, protocol-relative //, control characters, and malformed schemes.
 */
function safeHref(uri) {
    if (uri == null) return '';
    var raw = String(uri).trim();
    if (!raw) return '';
    // Reject ASCII control characters (including tabs/newlines used to obfuscate schemes)
    if (/[\u0000-\u001F\u007F]/.test(raw)) return '';
    // Reject protocol-relative URLs
    if (raw.startsWith('//')) return '';
    // Allow fragment references
    if (raw.startsWith('#')) return raw;
    // Allow explicit relative paths
    if (raw.startsWith('/') || raw.startsWith('./') || raw.startsWith('../')) return raw;
    // Check explicit URI scheme
    var schemeMatch = raw.match(/^([a-zA-Z][a-zA-Z0-9+.-]*):/);
    if (schemeMatch) {
        var scheme = schemeMatch[1].toLowerCase();
        if (scheme === 'http' || scheme === 'https') {
            try {
                var parsed = new URL(raw);
                if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
                    return raw;
                }
            } catch (_) {
                return '';
            }
            return '';
        }
        if (scheme === 'mailto') {
            return raw;
        }
        return '';
    }
    // Reject malformed schemes (any colon before the first '/', '?', or '#')
    if (/^[^/?#]*:/.test(raw)) return '';
    // Bare relative path (e.g. "docs/spec.pdf")
    return raw;
}

var SANITIZE_ALLOWED_TAGS = [
    'h1', 'h2', 'h3', 'h4', 'h5', 'h6',
    'p', 'br', 'hr',
    'strong', 'b', 'em', 'i', 'del', 's', 'u', 'sub', 'sup', 'kbd',
    'code', 'pre', 'blockquote',
    'ul', 'ol', 'li',
    'a', 'img',
    'table', 'thead', 'tbody', 'tfoot', 'tr', 'th', 'td',
    'dl', 'dt', 'dd',
    'span', 'div', 'details', 'summary', 'input'
];

var SANITIZE_ALLOWED_ATTR = [
    'href', 'src', 'alt', 'title', 'class', 'id',
    'align', 'colspan', 'rowspan', 'start', 'type', 'checked', 'disabled'
];

var SANITIZE_ALLOWED_TAG_SET = new Set(SANITIZE_ALLOWED_TAGS);
var SANITIZE_ALLOWED_ATTR_SET = new Set(SANITIZE_ALLOWED_ATTR);
var SANITIZE_DROP_CONTENT_TAGS = new Set(['script', 'style', 'iframe', 'object', 'embed', 'svg', 'math', 'noscript', 'template']);

/**
 * Sanitize rendered Markdown HTML before assigning to innerHTML.
 * Uses DOMPurify when available and enforces a strict DOMParser allowlist + safeHref check
 * (which also serves as a fail-closed fallback if the CDN script is unavailable).
 */
function sanitizeHtml(dirty) {
    if (!dirty) return '';
    var cleaned = String(dirty);
    if (typeof window !== 'undefined' && window.DOMPurify && typeof window.DOMPurify.sanitize === 'function') {
        cleaned = window.DOMPurify.sanitize(cleaned, {
            ALLOWED_TAGS: SANITIZE_ALLOWED_TAGS,
            ALLOWED_ATTR: SANITIZE_ALLOWED_ATTR,
            ALLOW_DATA_ATTR: false,
            FORBID_TAGS: ['iframe', 'script', 'style', 'svg', 'math', 'object', 'embed', 'form'],
            FORBID_ATTR: ['style', 'srcdoc']
        });
    }

    var doc = new DOMParser().parseFromString(cleaned, 'text/html');
    function cleanNode(node) {
        var children = Array.from(node.childNodes);
        for (var i = 0; i < children.length; i++) {
            var child = children[i];
            if (child.nodeType === 1) {
                var tag = child.tagName.toLowerCase();
                if (!SANITIZE_ALLOWED_TAG_SET.has(tag)) {
                    if (SANITIZE_DROP_CONTENT_TAGS.has(tag)) {
                        child.remove();
                    } else {
                        cleanNode(child);
                        while (child.firstChild) {
                            node.insertBefore(child.firstChild, child);
                        }
                        child.remove();
                    }
                    continue;
                }
                if (tag === 'input' && (child.getAttribute('type') || '').toLowerCase() !== 'checkbox') {
                    child.remove();
                    continue;
                }
                var attrs = Array.from(child.attributes);
                for (var j = 0; j < attrs.length; j++) {
                    var attrName = attrs[j].name.toLowerCase();
                    if (!SANITIZE_ALLOWED_ATTR_SET.has(attrName) || attrName.startsWith('on')) {
                        child.removeAttribute(attrs[j].name);
                        continue;
                    }
                    if (attrName === 'href' || attrName === 'src') {
                        var safeVal = safeHref(attrs[j].value);
                        if (!safeVal || (attrName === 'src' && (safeVal.startsWith('mailto:') || safeVal.startsWith('#')))) {
                            child.removeAttribute(attrs[j].name);
                        } else {
                            child.setAttribute(attrName, safeVal);
                        }
                    }
                }
                if (tag === 'input') {
                    child.setAttribute('disabled', '');
                }
                cleanNode(child);
            } else if (child.nodeType === 8) {
                child.remove();
            }
        }
    }
    cleanNode(doc.body);
    return doc.body.innerHTML;
}

/* ═══════════════════════════════════════════════════════════════
   Type → color mapping (injected from pkg/uitokens)
═══════════════════════════════════════════════════════════════ */
const TYPE_COLORS = {{.TypeColorsJSON}};
const DEFAULT_TYPE_COLOR = {{.DefaultTypeColor}};

function typeColor(type) {
    if (!type) return DEFAULT_TYPE_COLOR;
    const lower = String(type).trim().toLowerCase();
    if (Object.prototype.hasOwnProperty.call(TYPE_COLORS, lower)) {
        return TYPE_COLORS[lower];
    }
    for (const key in TYPE_COLORS) {
        if (!Object.prototype.hasOwnProperty.call(TYPE_COLORS, key)) continue;
        const escapedKey = key.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
        if (new RegExp('(?:^|\\W)' + escapedKey + '(?:$|\\W)').test(lower)) {
            return TYPE_COLORS[key];
        }
    }
    return DEFAULT_TYPE_COLOR;
}

/* ═══════════════════════════════════════════════════════════════
   Pre-computed indices
═══════════════════════════════════════════════════════════════ */

// Backlinks: for each concept id, which other concepts link TO it?
const backlinksIndex = {};
links.forEach(function(lnk) {
    if (!backlinksIndex[lnk.to]) backlinksIndex[lnk.to] = [];
    backlinksIndex[lnk.to].push(lnk.from);
});

// Node degree (in + out) for sizing
const degreeIndex = {};
links.forEach(function(lnk) {
    degreeIndex[lnk.from] = (degreeIndex[lnk.from] || 0) + 1;
    degreeIndex[lnk.to]   = (degreeIndex[lnk.to]   || 0) + 1;
});

/* ═══════════════════════════════════════════════════════════════
   App State
═══════════════════════════════════════════════════════════════ */
let cy                 = null;
let activeId           = null;
let kbFocusedId        = null;
let graphKeyboardBound = false;
let darkMode           = false;
let filterType         = '';
let searchQuery        = '';

/* ═══════════════════════════════════════════════════════════════
   Title
═══════════════════════════════════════════════════════════════ */
const bundleTitle = bundle.title || 'OKF Bundle';
document.getElementById('bundle-name').textContent = bundleTitle;
document.title = bundleTitle + ' — OKF Documentation';

/* ═══════════════════════════════════════════════════════════════
   marked.js — GFM alert extension
═══════════════════════════════════════════════════════════════ */
marked.use({
    renderer: {
        blockquote: function(quote) {
            var m = quote.match(/\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]/i);
            if (m) {
                var t = m[1].toUpperCase();
                var clean = quote.replace(/\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*<br\s*\/?>?/i, '');
                return '<blockquote class="alert alert-' + t.toLowerCase() + '">' + clean + '</blockquote>';
            }
            return '<blockquote>' + quote + '</blockquote>';
        }
    }
});

/* ═══════════════════════════════════════════════════════════════
   Graph — Cytoscape.js
═══════════════════════════════════════════════════════════════ */

function buildElements(fType, sQuery) {
    var nodes = [];
    var edges = [];

    var q = (sQuery || '').toLowerCase().trim();

    Object.values(concepts).forEach(function(c) {
        var matchType = !fType || (c.type || '').toLowerCase() === fType.toLowerCase();
        var matchSearch = !q ||
            (c.title || '').toLowerCase().includes(q) ||
            c.id.toLowerCase().includes(q) ||
            (c.description || '').toLowerCase().includes(q) ||
            (c.tags || []).join(' ').toLowerCase().includes(q);

        if (matchType && matchSearch) {
            var deg  = degreeIndex[c.id] || 0;
            var size = 20 + Math.min(deg * 4, 40); // 20–60 px
            nodes.push({
                group: 'nodes',
                data: {
                    id:          c.id,
                    label:       c.title || c.id,
                    type:        c.type  || '',
                    description: c.description || '',
                    color:       typeColor(c.type),
                    size:        size,
                }
            });
        }
    });

    var visibleIds = new Set(nodes.map(function(n) { return n.data.id; }));

    links.forEach(function(lnk) {
        if (visibleIds.has(lnk.from) && visibleIds.has(lnk.to)) {
            edges.push({
                group: 'edges',
                data: {
                    id:     lnk.from + '__' + lnk.to,
                    source: lnk.from,
                    target: lnk.to,
                }
            });
        }
    });

    return nodes.concat(edges);
}

function graphStyle() {
    var fontColor  = darkMode ? '#f1f5f9' : '#0f172a';
    var edgeColor  = darkMode ? '#475569' : '#cbd5e1';
    var bgColor    = darkMode ? '#1e293b' : '#ffffff';
    var focusColor = darkMode ? '#60a5fa' : '#2563eb';
    return [
        {
            selector: 'node',
            style: {
                'background-color':  'data(color)',
                'label':             'data(label)',
                'width':             'data(size)',
                'height':            'data(size)',
                'font-size':         11,
                'font-family':       'Inter, system-ui, sans-serif',
                'color':             fontColor,
                'text-valign':       'bottom',
                'text-halign':       'center',
                'text-margin-y':     4,
                'text-max-width':    120,
                'text-wrap':         'ellipsis',
                'border-width':      2,
                'border-color':      bgColor,
            }
        },
        {
            selector: 'node:selected',
            style: {
                'border-color': '#2563eb',
                'border-width': 3,
            }
        },
        {
            selector: 'node.faded',
            style: { 'opacity': 0.2 }
        },
        {
            selector: 'node.kb-focused',
            style: {
                'border-color':     focusColor,
                'border-width':     4,
                'underlay-color':   focusColor,
                'underlay-padding': 6,
                'underlay-opacity': darkMode ? 0.35 : 0.25,
                'underlay-shape':   'ellipse',
                'opacity':          1,
            }
        },
        {
            selector: 'edge',
            style: {
                'width':              1.5,
                'line-color':         edgeColor,
                'target-arrow-color': edgeColor,
                'target-arrow-shape': 'triangle',
                'curve-style':        'bezier',
                'opacity':            0.7,
            }
        },
        {
            selector: 'edge.faded',
            style: { 'opacity': 0.08 }
        },
    ];
}

function announceGraphStatus(message) {
    var statusEl = document.getElementById('graph-status');
    if (statusEl) {
        statusEl.textContent = message || '';
    }
}

function getSortedGraphNodes() {
    if (!cy) return [];
    return cy.nodes().toArray().sort(function(a, b) {
        var la = String(a.data('label') || a.id());
        var lb = String(b.data('label') || b.id());
        var cmp = la.localeCompare(lb);
        return cmp !== 0 ? cmp : String(a.id()).localeCompare(String(b.id()));
    });
}

function clearGraphFocus() {
    if (cy) {
        cy.nodes().removeClass('kb-focused');
    }
}

function focusGraphNode(node, idx, total) {
    if (!cy || !node || !node.length) return;
    kbFocusedId = node.id();
    cy.nodes().removeClass('kb-focused');
    node.addClass('kb-focused');

    var bb = node.renderedBoundingBox({ includeLabels: true });
    var margin = 20;
    if (bb.x1 < margin || bb.y1 < margin || bb.x2 > cy.width() - margin || bb.y2 > cy.height() - margin) {
        cy.center(node);
    }

    var title = node.data('label') || node.id();
    var type  = node.data('type') || 'Concept';
    announceGraphStatus(title + ' (' + type + '), ' + (idx + 1) + ' of ' + total);
}

function initGraph() {
    var graphEl = document.getElementById('graph');
    cy = cytoscape({
        container: graphEl,
        elements:  buildElements(filterType, searchQuery),
        style:     graphStyle(),
        layout:    { name: 'cose', animate: false, padding: 40, randomize: false },
        minZoom:   0.1,
        maxZoom:   5,
    });

    // Click node → load detail
    cy.on('tap', 'node', function(evt) {
        var id = evt.target.data('id');
        kbFocusedId = id;
        if (document.activeElement === graphEl) {
            cy.nodes().removeClass('kb-focused');
            evt.target.addClass('kb-focused');
        }
        loadDetail(id);
        highlightNode(id);
    });

    // Click background → unfade all
    cy.on('tap', function(evt) {
        if (evt.target === cy) {
            cy.elements().removeClass('faded');
            cy.elements().unselect();
        }
    });

    if (!graphKeyboardBound && graphEl) {
        graphKeyboardBound = true;

        graphEl.addEventListener('keydown', function(e) {
            if (!cy || e.ctrlKey || e.metaKey || e.altKey) return;

            var key = e.key;
            var isNavKey = (
                key === 'ArrowRight' || key === 'ArrowDown' ||
                key === 'ArrowLeft'  || key === 'ArrowUp'   ||
                key === 'Home'       || key === 'End'
            );
            var isActivateKey = (key === 'Enter' || key === ' ');

            if (isNavKey || isActivateKey) {
                e.preventDefault();
                var nodes = getSortedGraphNodes();
                if (nodes.length === 0) {
                    kbFocusedId = null;
                    announceGraphStatus('No concepts in graph');
                    return;
                }

                var curIdx = -1;
                if (kbFocusedId) {
                    for (var i = 0; i < nodes.length; i++) {
                        if (nodes[i].id() === kbFocusedId) {
                            curIdx = i;
                            break;
                        }
                    }
                }

                if (isNavKey) {
                    var nextIdx = 0;
                    if (key === 'ArrowRight' || key === 'ArrowDown') {
                        nextIdx = curIdx < 0 ? 0 : (curIdx + 1) % nodes.length;
                    } else if (key === 'ArrowLeft' || key === 'ArrowUp') {
                        nextIdx = curIdx < 0 ? nodes.length - 1 : (curIdx - 1 + nodes.length) % nodes.length;
                    } else if (key === 'Home') {
                        nextIdx = 0;
                    } else if (key === 'End') {
                        nextIdx = nodes.length - 1;
                    }
                    focusGraphNode(nodes[nextIdx], nextIdx, nodes.length);
                    return;
                }

                if (isActivateKey) {
                    e.stopPropagation();
                    var targetIdx = curIdx >= 0 ? curIdx : 0;
                    var targetNode = nodes[targetIdx];
                    kbFocusedId = targetNode.id();
                    cy.nodes().removeClass('kb-focused');
                    targetNode.addClass('kb-focused');
                    loadDetail(kbFocusedId);
                    highlightNode(kbFocusedId);
                    var title = targetNode.data('label') || kbFocusedId;
                    var type  = targetNode.data('type') || 'Concept';
                    announceGraphStatus('Opened ' + title + ' (' + type + ')');
                    return;
                }
            }

            if (key === 'Escape') {
                e.preventDefault();
                cy.elements().removeClass('faded');
                cy.elements().unselect();
                announceGraphStatus('Selection cleared');
                return;
            }

            if (key === '+' || key === '=') {
                e.preventDefault();
                var zoomIn = Math.min(cy.maxZoom(), cy.zoom() * 1.2);
                cy.zoom({ level: zoomIn, renderedPosition: { x: cy.width() / 2, y: cy.height() / 2 } });
                announceGraphStatus('Zoomed in to ' + Math.round(cy.zoom() * 100) + '%');
                return;
            }

            if (key === '-' || key === '_') {
                e.preventDefault();
                var zoomOut = Math.max(cy.minZoom(), cy.zoom() / 1.2);
                cy.zoom({ level: zoomOut, renderedPosition: { x: cy.width() / 2, y: cy.height() / 2 } });
                announceGraphStatus('Zoomed out to ' + Math.round(cy.zoom() * 100) + '%');
                return;
            }

            if (key === '0') {
                e.preventDefault();
                cy.fit(undefined, 40);
                announceGraphStatus('Graph view reset');
            }
        });

        graphEl.addEventListener('focus', function() {
            if (!cy || !kbFocusedId) return;
            var node = cy.getElementById(kbFocusedId);
            if (node && node.length) {
                cy.nodes().removeClass('kb-focused');
                node.addClass('kb-focused');
            }
        });

        graphEl.addEventListener('blur', function() {
            clearGraphFocus();
        });
    }
}

function highlightNode(id) {
    if (!cy) return;
    cy.elements().addClass('faded');
    var node = cy.getElementById(id);
    if (node && node.length) {
        var neighborhood = node.closedNeighborhood();
        neighborhood.removeClass('faded');
        cy.elements().unselect();
        node.select();
    }
}

function runLayout(layoutName) {
    if (!cy) return;
    cy.layout({ name: layoutName || 'cose', animate: true, animationDuration: 400, padding: 40 }).run();
}

function refreshGraph() {
    if (!cy) { initGraph(); return; }
    var prevNodes = getSortedGraphNodes();
    var prevIdx = -1;
    if (kbFocusedId) {
        for (var i = 0; i < prevNodes.length; i++) {
            if (prevNodes[i].id() === kbFocusedId) {
                prevIdx = i;
                break;
            }
        }
    }

    cy.elements().remove();
    cy.add(buildElements(filterType, searchQuery));
    cy.style(graphStyle());
    var name = document.getElementById('layout-select').value;
    cy.layout({ name: name, animate: false, padding: 40 }).run();

    var nodes = getSortedGraphNodes();
    var graphEl = document.getElementById('graph');
    if (nodes.length === 0) {
        kbFocusedId = null;
        if (document.activeElement === graphEl) {
            announceGraphStatus('No concepts in graph');
        }
        return;
    }

    if (kbFocusedId) {
        var stillExists = cy.getElementById(kbFocusedId);
        if (!stillExists || !stillExists.length) {
            if (prevIdx >= 0) {
                var clampedIdx = Math.min(prevIdx, nodes.length - 1);
                kbFocusedId = nodes[clampedIdx].id();
            } else {
                kbFocusedId = null;
            }
        }
        if (kbFocusedId && document.activeElement === graphEl) {
            var focusedNode = cy.getElementById(kbFocusedId);
            if (focusedNode && focusedNode.length) {
                cy.nodes().removeClass('kb-focused');
                focusedNode.addClass('kb-focused');
            }
        }
    }
}

/* ═══════════════════════════════════════════════════════════════
   Sidebar — type filter select population
═══════════════════════════════════════════════════════════════ */
function populateTypeFilter() {
    var sel   = document.getElementById('filter-type');
    var types = Array.from(new Set(
        Object.values(concepts).map(function(c) { return c.type; }).filter(Boolean)
    )).sort();
    types.forEach(function(t) {
        var opt = document.createElement('option');
        opt.value = t;
        opt.textContent = t;
        sel.appendChild(opt);
    });
}

/* ═══════════════════════════════════════════════════════════════
   Sidebar — nav tree
═══════════════════════════════════════════════════════════════ */
function renderNav() {
    var tree = document.getElementById('nav-tree');
    tree.innerHTML = '';

    var q = (searchQuery || '').toLowerCase().trim();

    var filtered = Object.values(concepts).filter(function(c) {
        var matchType = !filterType || (c.type || '').toLowerCase() === filterType.toLowerCase();
        var matchQ = !q ||
            (c.title || '').toLowerCase().includes(q) ||
            c.id.toLowerCase().includes(q) ||
            (c.description || '').toLowerCase().includes(q) ||
            (c.tags || []).join(' ').toLowerCase().includes(q);
        return matchType && matchQ;
    });

    if (filtered.length === 0) {
        tree.innerHTML = '<div class="nav-empty">No concepts found</div>';
        return;
    }

    // Group by type
    var groups = {};
    filtered.forEach(function(c) {
        var t = c.type || 'Other';
        if (!groups[t]) groups[t] = [];
        groups[t].push(c);
    });

    Object.keys(groups).sort().forEach(function(type) {
        var color = typeColor(type);

        var groupTitle = document.createElement('div');
        groupTitle.className = 'nav-group-title';
        var dot = document.createElement('span');
        dot.className = 'nav-dot';
        dot.style.background = color;
        groupTitle.appendChild(dot);
        groupTitle.appendChild(document.createTextNode(type));
        tree.appendChild(groupTitle);

        var ul = document.createElement('ul');
        ul.className = 'nav-list';

        var sorted = groups[type].slice().sort(function(a, b) {
            return (a.title || a.id).localeCompare(b.title || b.id);
        });

        sorted.forEach(function(c) {
            var li   = document.createElement('li');
            var item = document.createElement('button');
            item.type = 'button';
            item.className = 'nav-item' + (c.id === activeId ? ' active' : '');
            item.dataset.id = c.id;
            if (c.id === activeId) {
                item.setAttribute('aria-current', 'page');
            }

            var label = document.createElement('span');
            label.className = 'nav-item-label';
            label.textContent = c.title || c.id;
            item.appendChild(label);

            if (c.tags && c.tags[0]) {
                var tag = document.createElement('span');
                tag.className = 'nav-tag';
                tag.textContent = c.tags[0];
                item.appendChild(tag);
            }

            item.addEventListener('click', function() {
                loadDetail(c.id);
                if (cy) {
                    var node = cy.getElementById(c.id);
                    if (node && node.length) {
                        cy.animate({ center: { eles: node }, zoom: Math.max(cy.zoom(), 1.2) }, { duration: 300 });
                        highlightNode(c.id);
                    }
                }
                if (mobileMediaQuery.matches) {
                    setSidebarOpen(false);
                }
            });

            li.appendChild(item);
            ul.appendChild(li);
        });

        tree.appendChild(ul);
    });
}

/* ═══════════════════════════════════════════════════════════════
   Detail panel — concept renderer
═══════════════════════════════════════════════════════════════ */
function makeCodeBlocksFocusable(container) {
    if (!container) return;
    container.querySelectorAll('pre').forEach(function(pre) {
        pre.setAttribute('tabindex', '0');
        pre.setAttribute('role', 'region');
        pre.setAttribute('aria-label', 'Code block');
    });
}

async function loadDetail(id) {
    activeId = id;
    var meta = concepts[id];
    if (!meta) return;

    // Hide log overlay and empty state; show article
    document.getElementById('log-overlay').style.display    = 'none';
    document.getElementById('detail-empty').style.display   = 'none';
    document.getElementById('detail-content').hidden        = false;
    document.getElementById('graph-hint').style.display     = 'none';

    // Header
    var typeEl = document.getElementById('detail-type');
    typeEl.textContent   = meta.type || 'Concept';
    typeEl.style.background = typeColor(meta.type);
    document.getElementById('detail-title').textContent = meta.title || id;
    document.getElementById('detail-id').textContent    = id;

    // Frontmatter: description
    document.getElementById('detail-description').textContent = meta.description || '—';

    // Frontmatter: resource
    var resEl = document.getElementById('detail-resource');
    resEl.textContent = '';
    if (meta.resource) {
        var safeRes = safeHref(meta.resource);
        if (safeRes && /^https?:/i.test(safeRes)) {
            var resLink = document.createElement('a');
            resLink.setAttribute('href', safeRes);
            resLink.setAttribute('target', '_blank');
            resLink.setAttribute('rel', 'noopener noreferrer');
            resLink.textContent = meta.resource;
            resEl.appendChild(resLink);
        } else {
            resEl.textContent = meta.resource;
        }
    } else {
        resEl.textContent = '—';
    }

    // Frontmatter: tags
    var tagsEl = document.getElementById('detail-tags');
    tagsEl.textContent = '';
    if (meta.tags && meta.tags.length) {
        meta.tags.forEach(function(t) {
            var tagSpan = document.createElement('span');
            tagSpan.className = 'tag';
            tagSpan.textContent = String(t);
            tagsEl.appendChild(tagSpan);
        });
    } else {
        tagsEl.textContent = '—';
    }

    // Body: show loading placeholder, then fetch full concept
    var bodyEl = document.getElementById('detail-body');
    bodyEl.textContent = '';
    var loadingSpan = document.createElement('span');
    loadingSpan.style.color = 'var(--muted)';
    loadingSpan.style.fontSize = '12px';
    loadingSpan.textContent = 'Loading…';
    bodyEl.appendChild(loadingSpan);

    var concept = meta;
    try {
        var resp = await fetch('concepts/' + id + '.json');
        if (resp.ok) concept = await resp.json();
    } catch (_) { /* fall back to index entry */ }

    // OKF v0.3 Trust, Lifecycle & Computation Signals Rendering
    var trustEl = document.getElementById('detail-trust');
    trustEl.textContent = '';
    var trustSection = document.createElement('div');
    trustSection.className = 'trust-section';
    var badgesRow = document.createElement('div');
    badgesRow.className = 'trust-badges-row';
    trustSection.appendChild(badgesRow);
    var hasTrustInfo = false;

    var statusVal = (concept.status || meta.status || '').toLowerCase();
    if (statusVal) {
        hasTrustInfo = true;
        var statusClass = safeClassToken(statusVal);
        var statusBadge = document.createElement('span');
        statusBadge.className = 'trust-badge' + (statusClass ? ' status-' + statusClass : '');
        statusBadge.textContent = '● ' + statusVal;
        badgesRow.appendChild(statusBadge);
    }

    var supBy = concept.supersededBy || meta.supersededBy || '';
    if (supBy) {
        hasTrustInfo = true;
        var supBadge = document.createElement('span');
        supBadge.className = 'trust-badge status-deprecated';
        supBadge.textContent = '↪ Superseded by: ' + supBy;
        badgesRow.appendChild(supBadge);
    }

    var tierVal = (concept.trustTier || meta.trustTier || 'unverified').toLowerCase();
    hasTrustInfo = true;
    var tierClass = safeClassToken(tierVal);
    var tierBadge = document.createElement('span');
    tierBadge.className = 'trust-badge' + (tierClass ? ' tier-' + tierClass : '');
    tierBadge.textContent = '🛡️ ' + tierVal;
    badgesRow.appendChild(tierBadge);

    var staleStr = concept.staleAfter || meta.staleAfter;
    if (staleStr) {
        hasTrustInfo = true;
        var isStale = new Date(staleStr) <= new Date();
        var fClass = isStale ? 'freshness-stale' : 'freshness-ok';
        var fIcon = isStale ? '⚠️ Stale' : '⏳ Fresh';
        var staleBadge = document.createElement('span');
        staleBadge.className = 'trust-badge ' + fClass;
        staleBadge.textContent = fIcon + ' (stale: ' + staleStr + ')';
        badgesRow.appendChild(staleBadge);
    }

    var compRuntime = concept.runtime || (concept.attestation && concept.attestation.executor) || (concept.executor && concept.executor.resource) || '';
    var compQuery = concept.sanctionedQuery || (concept.attestation && concept.attestation.query) || concept.computation || '';
    var compAttester = (concept.attester && concept.attester.resource) || (concept.attestation && concept.attestation.attester) || '';
    if (concept.attestation || concept.runtime || compQuery) {
        hasTrustInfo = true;
        var attCard = document.createElement('div');
        attCard.className = 'attestation-card';
        var attStrong = document.createElement('strong');
        attStrong.textContent = '⚡ Attested Computation';
        attCard.appendChild(attStrong);
        if (compRuntime) {
            attCard.appendChild(document.createTextNode(' '));
            var rtSpan = document.createElement('span');
            rtSpan.style.color = 'var(--muted)';
            rtSpan.textContent = '(' + compRuntime + ')';
            attCard.appendChild(rtSpan);
        }
        if (compQuery) {
            var qPre = document.createElement('pre');
            var qCode = document.createElement('code');
            qCode.textContent = compQuery;
            qPre.appendChild(qCode);
            attCard.appendChild(qPre);
        }
        if (compAttester) {
            var attDiv = document.createElement('div');
            attDiv.style.color = 'var(--muted)';
            attDiv.style.fontSize = '10px';
            attDiv.style.marginTop = '4px';
            attDiv.textContent = 'Attester: ' + compAttester;
            attCard.appendChild(attDiv);
        }
        trustSection.appendChild(attCard);
    }

    if (hasTrustInfo) {
        trustEl.appendChild(trustSection);
    }

    // Render markdown body (sanitized)
    try {
        bodyEl.innerHTML = sanitizeHtml(marked.parse(concept.body || '*No content.*'));
    } catch (e) {
        bodyEl.textContent = '';
        var fallbackPre = document.createElement('pre');
        fallbackPre.textContent = concept.body || '';
        bodyEl.appendChild(fallbackPre);
    }
    makeCodeBlocksFocusable(bodyEl);

    // Rewrite internal markdown links to in-app navigation
    bodyEl.querySelectorAll('a[href]').forEach(function(a) {
        var href = a.getAttribute('href');
        if (!href || href.startsWith('http') || href.startsWith('//') || href.startsWith('mailto:') || href.startsWith('#')) return;
        var path = href.split('#')[0].replace(/\.md$/, '');
        var resolved = resolveConceptId(path, id);
        if (resolved && concepts[resolved]) {
            a.setAttribute('href', '#');
            a.classList.add('internal');
            a.addEventListener('click', (function(rid) {
                return function(e) { e.preventDefault(); loadDetail(rid); highlightNode(rid); };
            }(resolved)));
        }
    });

    // Backlinks (Cited by)
    var bl       = backlinksIndex[id] || [];
    var blSec    = document.getElementById('detail-backlinks');
    var blList   = document.getElementById('backlinks-list');
    blList.textContent = '';
    if (bl.length) {
        blSec.hidden  = false;
        bl.forEach(function(fromId) {
            var fc = concepts[fromId];
            var li = document.createElement('li');
            var a = document.createElement('a');
            a.setAttribute('href', '#');
            a.dataset.id = fromId;
            a.textContent = fc ? (fc.title || fromId) : fromId;
            a.addEventListener('click', function(e) {
                e.preventDefault();
                loadDetail(fromId);
                highlightNode(fromId);
            });
            li.appendChild(a);
            blList.appendChild(li);
        });
    } else {
        blSec.hidden = true;
    }

    // Citations
    var citEl = document.getElementById('detail-citations');
    citEl.textContent = '';
    if (concept.citations && concept.citations.length) {
        var citSec = document.createElement('div');
        citSec.className = 'citations-section';
        var citHeading = document.createElement('h2');
        citHeading.textContent = 'Citations & Sources';
        citSec.appendChild(citHeading);

        concept.citations.forEach(function(c) {
            var rawUri = c.uri || '';
            var safeUri = safeHref(rawUri);
            var isExternal = /^https?:/i.test(safeUri);
            var host = rawUri;
            if (isExternal) {
                try { host = new URL(safeUri).hostname; } catch(_) {}
            } else if (!safeUri && rawUri) {
                host = 'Blocked unsafe URI';
            }

            var card = document.createElement('div');
            card.className = 'citation-card';

            var numSpan = document.createElement('span');
            numSpan.className = 'citation-num';
            numSpan.textContent = '[' + (c.number != null ? c.number : '') + ']';
            card.appendChild(numSpan);

            var infoDiv = document.createElement('div');
            var titleDiv = document.createElement('div');
            if (safeUri) {
                var link = document.createElement('a');
                link.setAttribute('href', safeUri);
                if (isExternal) {
                    link.setAttribute('target', '_blank');
                    link.setAttribute('rel', 'noopener noreferrer');
                }
                link.textContent = (c.title || safeUri) + (isExternal ? ' ↗' : '');
                titleDiv.appendChild(link);
            } else {
                var plainTitle = document.createElement('span');
                plainTitle.textContent = c.title || rawUri;
                titleDiv.appendChild(plainTitle);
            }
            infoDiv.appendChild(titleDiv);

            var hostDiv = document.createElement('div');
            hostDiv.className = 'citation-host';
            hostDiv.textContent = host;
            infoDiv.appendChild(hostDiv);

            card.appendChild(infoDiv);
            citSec.appendChild(card);
        });

        citEl.appendChild(citSec);
    }

    // Scroll detail panel to top
    document.getElementById('detail').scrollTop = 0;

    // Update nav active state
    document.querySelectorAll('.nav-item').forEach(function(el) {
        var isActive = el.dataset.id === id;
        el.classList.toggle('active', isActive);
        if (isActive) {
            el.setAttribute('aria-current', 'page');
        } else {
            el.removeAttribute('aria-current');
        }
    });

    // Update hash without triggering hashchange re-render
    history.replaceState(null, '', '#/concept/' + id);
}

/**
 * resolveConceptId resolves a relative or bare path from a markdown link
 * to an absolute concept ID present in the bundle.
 */
function resolveConceptId(path, fromId) {
    if (!path) return null;
    // OKF v0.3 leading "/" anchors at the bundle root
    if (path.charAt(0) === '/') {
        var rootId = path.replace(/^\/+/, '');
        return concepts[rootId] ? rootId : null;
    }
    if (concepts[path]) return path;
    // Relative resolution from fromId directory
    if (fromId) {
        var parts  = fromId.split('/');
        parts.pop();
        var hparts = path.split('/');
        var res    = parts.slice();
        for (var i = 0; i < hparts.length; i++) {
            var p = hparts[i];
            if (p === '..') { res.pop(); }
            else if (p && p !== '.') { res.push(p); }
        }
        var resolved = res.join('/');
        if (concepts[resolved]) return resolved;
    }
    // Suffix match fallback
    var norm = path.replace(/^\.\//, '');
    for (var cid in concepts) {
        if (cid === norm || cid.endsWith('/' + norm)) return cid;
    }
    return null;
}

/* ═══════════════════════════════════════════════════════════════
   Update Log overlay
═══════════════════════════════════════════════════════════════ */
function showLog() {
    document.getElementById('detail-empty').style.display  = 'none';
    document.getElementById('detail-content').hidden       = true;
    document.getElementById('graph-hint').style.display    = 'none';
    var overlay = document.getElementById('log-overlay');
    overlay.style.display = 'block';
    var logBody = document.getElementById('log-body');
    if (bundle.log) {
        try { logBody.innerHTML = sanitizeHtml(marked.parse(bundle.log)); }
        catch(e) { logBody.textContent = bundle.log; }
    } else {
        logBody.textContent = '';
        var emptyP = document.createElement('p');
        emptyP.style.color = 'var(--muted)';
        emptyP.textContent = 'No update log available in this bundle.';
        logBody.appendChild(emptyP);
    }
    makeCodeBlocksFocusable(logBody);
    document.getElementById('detail').scrollTop = 0;
}

document.getElementById('log-btn').addEventListener('click', function() {
    showLog();
    if (mobileMediaQuery.matches) {
        setSidebarOpen(false);
    }
});

document.getElementById('close-log').addEventListener('click', function() {
    document.getElementById('log-overlay').style.display = 'none';
    if (activeId) {
        document.getElementById('detail-content').hidden = false;
    } else {
        document.getElementById('detail-empty').style.display = 'flex';
        document.getElementById('graph-hint').style.display   = '';
    }
});

/* ═══════════════════════════════════════════════════════════════
   Theme toggle
═══════════════════════════════════════════════════════════════ */
var sunIcon  = document.getElementById('sun-icon');
var moonIcon = document.getElementById('moon-icon');

function applyTheme(isDark) {
    darkMode = isDark;
    document.documentElement.classList.toggle('dark', isDark);
    sunIcon.style.display  = isDark ? 'block' : 'none';
    moonIcon.style.display = isDark ? 'none'  : 'block';
    var themeBtn = document.getElementById('theme-btn');
    if (themeBtn) themeBtn.setAttribute('aria-pressed', isDark ? 'true' : 'false');
    if (cy) cy.style(graphStyle());
}

document.getElementById('theme-btn').addEventListener('click', function() {
    applyTheme(!darkMode);
});

/* ═══════════════════════════════════════════════════════════════
   Event wiring
═══════════════════════════════════════════════════════════════ */
var mobileMediaQuery = window.matchMedia('(max-width: 680px)');
var menuBtn          = document.getElementById('menu-btn');
var sidebarEl        = document.getElementById('sidebar');
var sidebarBackdrop  = document.getElementById('sidebar-backdrop');
var sidebarOpen      = false;

function setSidebarOpen(isOpen, options) {
    var opts = options || {};
    sidebarOpen = Boolean(isOpen) && mobileMediaQuery.matches;
    sidebarEl.classList.toggle('sidebar-open', sidebarOpen);
    menuBtn.setAttribute('aria-expanded', sidebarOpen ? 'true' : 'false');
    sidebarBackdrop.hidden = !sidebarOpen;

    if (sidebarOpen) {
        var searchInput = document.getElementById('search');
        if (searchInput) searchInput.focus();
    } else if (opts.returnFocus && menuBtn) {
        menuBtn.focus();
    }
}

menuBtn.addEventListener('click', function() {
    setSidebarOpen(!sidebarOpen);
});

sidebarBackdrop.addEventListener('click', function() {
    setSidebarOpen(false, { returnFocus: true });
});

document.addEventListener('keydown', function(e) {
    if (e.key === 'Escape' && sidebarOpen) {
        setSidebarOpen(false, { returnFocus: true });
    }
});

function handleViewportChange(e) {
    if (!e.matches && sidebarOpen) {
        setSidebarOpen(false);
    }
    if (cy) {
        cy.resize();
    }
}

if (mobileMediaQuery.addEventListener) {
    mobileMediaQuery.addEventListener('change', handleViewportChange);
} else if (mobileMediaQuery.addListener) {
    mobileMediaQuery.addListener(handleViewportChange);
}

document.getElementById('search').addEventListener('input', function(e) {
    searchQuery = e.target.value;
    renderNav();
    refreshGraph();
});

document.getElementById('filter-type').addEventListener('change', function(e) {
    filterType = e.target.value;
    renderNav();
    refreshGraph();
});

document.getElementById('layout-select').addEventListener('change', function(e) {
    runLayout(e.target.value);
});

document.getElementById('reset-btn').addEventListener('click', function() {
    if (cy) cy.fit(undefined, 40);
});

/* ═══════════════════════════════════════════════════════════════
   Hash router
═══════════════════════════════════════════════════════════════ */
function route() {
    var hash = window.location.hash;
    if (hash.startsWith('#/concept/')) {
        var id = decodeURIComponent(hash.slice('#/concept/'.length));
        if (concepts[id]) {
            loadDetail(id);
            highlightNode(id);
        }
    } else if (hash === '#/log') {
        showLog();
    }
}

window.addEventListener('hashchange', route);

/* ═══════════════════════════════════════════════════════════════
   Bootstrap
═══════════════════════════════════════════════════════════════ */

// Light theme by default; honour system preference on first visit
applyTheme(window.matchMedia('(prefers-color-scheme: dark)').matches);

populateTypeFilter();
renderNav();
initGraph();
route();
</script>
</body>
</html>
`
