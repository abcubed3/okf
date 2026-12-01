(function (global) {
  'use strict';

  function escapeHTML(str) {
    return String(str == null ? '' : str)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function isSafeHref(rawHref) {
    var href = String(rawHref || '').trim();
    if (!href) return false;
    var lower = href.toLowerCase().replace(/[\u0000-\u0020]+/g, '');
    if (
      lower.indexOf('javascript:') === 0 ||
      lower.indexOf('data:') === 0 ||
      lower.indexOf('vbscript:') === 0
    ) {
      return false;
    }
    return true;
  }

  function formatEmphasis(text) {
    var out = text;
    out = out.replace(/~~([^~\n]+)~~/g, '<del>$1</del>');
    out = out.replace(/\*\*([^*\n]+?)\*\*/g, '<strong>$1</strong>');
    out = out.replace(/(^|[^\w])__([^_\n]+?)__(?=[^\w]|$)/g, '$1<strong>$2</strong>');
    out = out.replace(/\*([^*\n]+?)\*/g, '<em>$1</em>');
    out = out.replace(/(^|[^\w])_([^_\n]+?)_(?=[^\w]|$)/g, '$1<em>$2</em>');
    return out;
  }

  function stripOptionalTitle(rawTarget) {
    return rawTarget
      .replace(/\s+(?:&quot;(?:(?!&quot;)[\s\S])*?&quot;|&#39;(?:(?!&#39;)[\s\S])*?&#39;|"[^"]*")$/, '')
      .trim();
  }

  function unescapeAttr(val) {
    return val
      .replace(/&amp;/g, '&')
      .replace(/&quot;/g, '"')
      .replace(/&#39;/g, "'");
  }

  function formatInline(escapedText, idPrefix) {
    var prefix = escapeHTML(idPrefix || '');
    var tokens = [];

    function pushToken(html) {
      var idx = tokens.length;
      tokens.push(html);
      return '\x00TOK' + idx + '\x00';
    }

    function restoreTokens(str) {
      return str.replace(/\x00TOK(\d+)\x00/g, function (_, i) {
        return tokens[Number(i)] || '';
      });
    }

    // Prevent raw NUL bytes in input from colliding with token placeholders.
    var out = String(escapedText || '').replace(/\x00/g, '');

    // 1. Code spans
    out = out.replace(/`([^`]+)`/g, function (_, code) {
      return pushToken('<code>' + code + '</code>');
    });

    // 2. Images ![alt](target)
    out = out.replace(
      /!\[([^\]]*)\]\(([^)\s]+(?:\s+(?:&quot;(?:(?!&quot;)[\s\S])*?&quot;|&#39;(?:(?!&#39;)[\s\S])*?&#39;|"[^"]*"))?)\)/g,
      function (_, alt, rawTarget) {
        var href = unescapeAttr(stripOptionalTitle(rawTarget));
        var renderedAlt = restoreTokens(alt);
        var label = renderedAlt ? '[Image: ' + renderedAlt + ']' : '[Image]';
        if (isSafeHref(href) && /^https?:\/\//i.test(href)) {
          return pushToken(
            '<a href="#" class="okf-link" data-okf-href="' + escapeHTML(href) + '">' + label + '</a>'
          );
        }
        return pushToken('<span class="muted-note">' + label + '</span>');
      }
    );

    // 3. Links [label](target)
    out = out.replace(
      /\[([^\]]+)\]\(([^)\s]+(?:\s+(?:&quot;(?:(?!&quot;)[\s\S])*?&quot;|&#39;(?:(?!&#39;)[\s\S])*?&#39;|"[^"]*"))?)\)/g,
      function (_, label, rawTarget) {
        var href = unescapeAttr(stripOptionalTitle(rawTarget));
        var renderedLabel = restoreTokens(formatEmphasis(label));
        if (!isSafeHref(href)) {
          return pushToken(renderedLabel);
        }
        return pushToken(
          '<a href="#" class="okf-link" data-okf-href="' + escapeHTML(href) + '">' + renderedLabel + '</a>'
        );
      }
    );

    // 4. Footnote references [^id]
    out = out.replace(/\[\^([^\]]+)\]/g, function (_, fid) {
      return pushToken(
        '<sup class="fn-ref"><a href="#' + prefix + 'fn-' + fid + '" class="okf-fn-link" data-fn="' + fid + '">[' + fid + ']</a></sup>'
      );
    });

    // 5. Emphasis outside HTML tags and code spans
    out = formatEmphasis(out);

    // 6. Restore protected tokens
    return restoreTokens(out);
  }

  function splitTableRow(line) {
    var trimmed = line.trim();
    if (trimmed.charAt(0) === '|') trimmed = trimmed.slice(1);
    if (trimmed.charAt(trimmed.length - 1) === '|') trimmed = trimmed.slice(0, -1);
    return trimmed.split('|').map(function (c) { return c.trim(); });
  }

  function isTableSeparator(line) {
    return /^\s*\|?(\s*:?-{3,}:?\s*\|)+\s*:?-{3,}:?\s*\|?\s*$/.test(line);
  }

  function render(markdownText, opts) {
    var options = opts || {};
    var idPrefix = options.idPrefix ? String(options.idPrefix) : '';
    var src = String(markdownText == null ? '' : markdownText).replace(/\r\n?/g, '\n');

    if (options.stripFrontmatter) {
      src = src.replace(/^---\n(?:[\s\S]*?\n)?---(?:\n|$)/, '');
    }

    if (!src.trim()) return '<p class="muted-note">No content.</p>';

    var lines = src.split('\n');
    var html = [];
    var footnotes = [];
    var i = 0;

    while (i < lines.length) {
      var line = lines[i];

      // Fenced code blocks
      var fenceMatch = line.match(/^ {0,3}(```+|~~~+)(.*)$/);
      if (fenceMatch) {
        var fence = fenceMatch[1];
        var fenceChar = fence.charAt(0);
        var fenceLen = fence.length;
        var closeRe = new RegExp('^ {0,3}' + fenceChar + '{' + fenceLen + ',}\\s*$');
        var lang = escapeHTML(fenceMatch[2].trim());
        var codeLines = [];
        i++;
        while (i < lines.length && !closeRe.test(lines[i])) {
          codeLines.push(escapeHTML(lines[i]));
          i++;
        }
        if (i < lines.length) i++;
        var cls = lang ? ' class="language-' + lang + '"' : '';
        html.push('<pre><code' + cls + '>' + codeLines.join('\n') + '</code></pre>');
        continue;
      }

      // Blank line
      if (!line.trim()) {
        i++;
        continue;
      }

      // Footnote definitions [^id]: text (including empty or indented multi-line)
      var fnDef = line.match(/^\[\^([^\]]+)\]:\s*(.*)$/);
      if (fnDef) {
        var fnParts = [];
        if (fnDef[2].trim()) fnParts.push(fnDef[2].trim());
        i++;
        while (i < lines.length) {
          var contMatch = lines[i].match(/^(?: {2,}|\t)(.*)$/);
          if (!contMatch || !contMatch[1].trim()) break;
          fnParts.push(contMatch[1].trim());
          i++;
        }
        footnotes.push({
          id: escapeHTML(fnDef[1]),
          text: formatInline(escapeHTML(fnParts.join(' ')), idPrefix),
        });
        continue;
      }

      // Horizontal rule
      if (/^ {0,3}([-*_])(?:\s*\1){2,}\s*$/.test(line)) {
        html.push('<hr>');
        i++;
        continue;
      }

      // ATX heading (supports empty headings like "# " without stalling)
      var hMatch = line.match(/^ {0,3}(#{1,6})(?:\s+(.*))?$/);
      if (hMatch) {
        var level = hMatch[1].length;
        var rawHeading = (hMatch[2] || '').replace(/\s+#+\s*$/, '').replace(/^#+\s*$/, '').trim();
        html.push('<h' + level + '>' + formatInline(escapeHTML(rawHeading), idPrefix) + '</h' + level + '>');
        i++;
        continue;
      }

      // GFM Table
      if (i + 1 < lines.length && line.indexOf('|') !== -1 && isTableSeparator(lines[i + 1])) {
        var headers = splitTableRow(line);
        i += 2;
        var rows = [];
        while (i < lines.length && lines[i].trim() && lines[i].indexOf('|') !== -1) {
          rows.push(splitTableRow(lines[i]));
          i++;
        }
        var tbl = '<table><thead><tr>' +
          headers.map(function (h) { return '<th>' + formatInline(escapeHTML(h), idPrefix) + '</th>'; }).join('') +
          '</tr></thead><tbody>' +
          rows.map(function (r) {
            return '<tr>' + headers.map(function (_, idx) {
              return '<td>' + formatInline(escapeHTML(r[idx] || ''), idPrefix) + '</td>';
            }).join('') + '</tr>';
          }).join('') +
          '</tbody></table>';
        html.push(tbl);
        continue;
      }

      // Blockquote
      if (/^ {0,3}>\s?/.test(line)) {
        var bqLines = [];
        while (i < lines.length && /^ {0,3}>\s?/.test(lines[i])) {
          bqLines.push(lines[i].replace(/^ {0,3}>\s?/, ''));
          i++;
        }
        html.push('<blockquote><p>' + formatInline(escapeHTML(bqLines.join(' ')), idPrefix) + '</p></blockquote>');
        continue;
      }

      // Unordered / Ordered Lists
      if (/^ {0,3}[-*+]\s+/.test(line) || /^ {0,3}\d+\.\s+/.test(line)) {
        var ordered = /^ {0,3}\d+\.\s+/.test(line);
        var tag = ordered ? 'ol' : 'ul';
        var items = [];
        while (
          i < lines.length &&
          (ordered ? /^ {0,3}\d+\.\s+/.test(lines[i]) : /^ {0,3}[-*+]\s+/.test(lines[i]))
        ) {
          var itemText = ordered
            ? lines[i].replace(/^ {0,3}\d+\.\s+/, '')
            : lines[i].replace(/^ {0,3}[-*+]\s+/, '');
          items.push('<li>' + formatInline(escapeHTML(itemText), idPrefix) + '</li>');
          i++;
        }
        html.push('<' + tag + '>' + items.join('') + '</' + tag + '>');
        continue;
      }

      // Paragraph
      var pLines = [];
      while (
        i < lines.length &&
        lines[i].trim() &&
        !/^ {0,3}(```|~~~|#{1,6}(?:\s|$)|>\s?|[-*+]\s+|\d+\.\s+|([-*_])(?:\s*\2){2,}\s*$)/.test(lines[i]) &&
        !/^\[\^([^\]]+)\]:/.test(lines[i])
      ) {
        if (i + 1 < lines.length && lines[i].indexOf('|') !== -1 && isTableSeparator(lines[i + 1])) {
          break;
        }
        pLines.push(lines[i]);
        i++;
      }
      if (pLines.length === 0) {
        pLines.push(lines[i]);
        i++;
      }
      html.push('<p>' + formatInline(escapeHTML(pLines.join('\n')), idPrefix) + '</p>');
    }

    if (footnotes.length > 0) {
      var safePrefix = escapeHTML(idPrefix);
      html.push('<section class="footnotes"><hr><ol>' +
        footnotes.map(function (f) {
          return '<li id="' + safePrefix + 'fn-' + f.id + '"><strong>[' + f.id + ']</strong> ' + f.text + '</li>';
        }).join('') +
        '</ol></section>');
    }

    return html.join('\n');
  }

  global.OKFMarkdown = {
    render: render,
    escapeHTML: escapeHTML,
    isSafeHref: isSafeHref,
  };

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = global.OKFMarkdown;
  }
})(typeof window !== 'undefined' ? window : globalThis);
