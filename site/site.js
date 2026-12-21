(function () {
  "use strict";

  function initThemeToggle() {
    var btn = document.getElementById("theme-toggle");
    if (!btn) return;

    function syncLabel(theme) {
      var next = theme === "light" ? "dark" : "light";
      btn.setAttribute("aria-label", "Switch to " + next + " mode");
      btn.setAttribute("title", "Switch to " + next + " mode");
    }

    syncLabel(document.documentElement.dataset.theme || "dark");

    btn.addEventListener("click", function () {
      var current = document.documentElement.dataset.theme === "light" ? "light" : "dark";
      var next = current === "dark" ? "light" : "dark";
      document.documentElement.dataset.theme = next;
      try {
        localStorage.setItem("duckparq-theme", next);
      } catch (e) {}
      var meta = document.querySelector('meta[name="theme-color"]');
      var bg = getComputedStyle(document.documentElement)
        .getPropertyValue("--dp-bg-landing")
        .trim();
      if (meta && bg) {
        meta.setAttribute("content", bg);
      }
      syncLabel(next);
    });
  }

  function initTabs() {
    var containers = document.querySelectorAll("[data-tabs]");
    Array.prototype.forEach.call(containers, function (container) {
      var tablist = container.querySelector('[role="tablist"]');
      if (!tablist) return;
      var tabs = Array.prototype.slice.call(tablist.querySelectorAll('[role="tab"]'));
      if (!tabs.length) return;

      function activateTab(targetTab, options) {
        var focus = options && options.focus;
        var updateHash = options && options.updateHash;

        tabs.forEach(function (tab) {
          var isSelected = tab === targetTab;
          tab.setAttribute("aria-selected", isSelected ? "true" : "false");
          tab.tabIndex = isSelected ? 0 : -1;

          var panelId = tab.getAttribute("aria-controls");
          if (panelId) {
            var panel = document.getElementById(panelId);
            if (panel) {
              panel.hidden = !isSelected;
            }
          }
        });

        if (focus) {
          targetTab.focus();
        }

        if (updateHash) {
          var hash = targetTab.getAttribute("data-tab-hash");
          if (hash && window.history && typeof window.history.replaceState === "function") {
            try {
              window.history.replaceState(null, "", "#" + hash);
            } catch (e) {}
          }
        }
      }

      function syncFromHash() {
        var currentHash = window.location.hash ? window.location.hash.slice(1) : "";
        if (!currentHash) return false;
        for (var i = 0; i < tabs.length; i++) {
          if (tabs[i].getAttribute("data-tab-hash") === currentHash) {
            activateTab(tabs[i], { focus: false, updateHash: false });
            return true;
          }
        }
        return false;
      }

      tabs.forEach(function (tab, index) {
        tab.addEventListener("click", function () {
          activateTab(tab, { focus: false, updateHash: true });
        });

        tab.addEventListener("keydown", function (event) {
          var nextIndex = null;
          if (event.key === "ArrowRight") {
            nextIndex = (index + 1) % tabs.length;
          } else if (event.key === "ArrowLeft") {
            nextIndex = (index - 1 + tabs.length) % tabs.length;
          } else if (event.key === "Home") {
            nextIndex = 0;
          } else if (event.key === "End") {
            nextIndex = tabs.length - 1;
          }

          if (nextIndex !== null) {
            event.preventDefault();
            activateTab(tabs[nextIndex], { focus: true, updateHash: true });
          }
        });
      });

      if (!syncFromHash()) {
        var initial = tabs.filter(function (t) {
          return t.getAttribute("aria-selected") === "true";
        })[0];
        activateTab(initial || tabs[0], { focus: false, updateHash: false });
      }

      window.addEventListener("hashchange", syncFromHash);
    });
  }

  function fallbackCopy(text) {
    var textarea = document.createElement("textarea");
    textarea.value = text;
    textarea.setAttribute("readonly", "");
    textarea.style.position = "fixed";
    textarea.style.top = "-9999px";
    textarea.style.left = "-9999px";
    document.body.appendChild(textarea);
    textarea.select();
    var ok = false;
    try {
      ok = document.execCommand("copy");
    } catch (e) {
      ok = false;
    }
    document.body.removeChild(textarea);
    return ok;
  }

  function initCopyButtons() {
    var buttons = document.querySelectorAll(".code-copy-btn");
    Array.prototype.forEach.call(buttons, function (btn) {
      var defaultLabel = btn.getAttribute("data-label") || btn.textContent.trim() || "Copy";
      btn.setAttribute("data-label", defaultLabel);
      var timer = null;

      function markCopied() {
        btn.textContent = "Copied";
        btn.setAttribute("data-copied", "true");
        if (timer) {
          clearTimeout(timer);
        }
        timer = setTimeout(function () {
          btn.textContent = defaultLabel;
          btn.removeAttribute("data-copied");
        }, 1800);
      }

      btn.addEventListener("click", function () {
        var block = btn.closest(".code-block");
        if (!block) return;
        var code = block.querySelector("pre code") || block.querySelector("pre");
        if (!code) return;
        var text = typeof code._rawCode === "string" ? code._rawCode : code.textContent || "";

        if (navigator.clipboard && typeof navigator.clipboard.writeText === "function") {
          navigator.clipboard
            .writeText(text)
            .then(markCopied)
            .catch(function () {
              if (fallbackCopy(text)) markCopied();
            });
        } else if (fallbackCopy(text)) {
          markCopied();
        }
      });
    });
  }

  function escapeHtml(str) {
    return str
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;");
  }

  function parseHighlightLines(spec) {
    var set = Object.create(null);
    if (!spec) return { set: set, count: 0 };
    var count = 0;
    spec.split(",").forEach(function (part) {
      var trimmed = part.trim();
      if (!trimmed) return;
      var range = trimmed.split("-");
      if (range.length === 2) {
        var start = parseInt(range[0], 10);
        var end = parseInt(range[1], 10);
        if (!isNaN(start) && !isNaN(end) && end >= start) {
          for (var i = start; i <= end; i++) {
            if (!set[i]) {
              set[i] = true;
              count++;
            }
          }
        }
      } else {
        var num = parseInt(trimmed, 10);
        if (!isNaN(num) && !set[num]) {
          set[num] = true;
          count++;
        }
      }
    });
    return { set: set, count: count };
  }

  function appendToken(lines, cls, text) {
    var parts = text.split("\n");
    for (var i = 0; i < parts.length; i++) {
      if (i > 0) lines.push("");
      if (parts[i]) {
        var escaped = escapeHtml(parts[i]);
        lines[lines.length - 1] += cls
          ? '<span class="tok-' + cls + '">' + escaped + "</span>"
          : escaped;
      }
    }
  }

  var LANG_PATTERNS = {
    js: [
      ["cmt", /\/\/[^\n]*|\/\*[\s\S]*?\*\//y],
      ["str", /`(?:\\[\s\S]|[^\\`])*`|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'/y],
      ["kw", /\b(?:const|let|var|function|return|new|async|await|try|catch|finally|if|else|for|of|in|while|switch|case|break|continue|throw|import|from|export|default|class|extends|typeof|void|true|false|null|undefined|require)\b/y],
      ["num", /\b\d+(?:\.\d+)?\b/y],
      ["fn", /\b[a-zA-Z_$][\w$]*(?=\s*\()/y],
      ["type", /\b[A-Z][A-Za-z0-9_]*\b/y],
      ["punct", /[{}()[\].,;:+\-*/=<>!&|?]+/y],
    ],
    python: [
      ["cmt", /#[^\n]*/y],
      ["str", /(?:[fFrRbBuU]{1,2})?(?:"""[\s\S]*?"""|'''[\s\S]*?'''|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*')/y],
      ["var", /@[A-Za-z_][\w.]*/y],
      ["kw", /\b(?:import|from|as|def|return|with|class|if|elif|else|for|in|while|try|except|finally|raise|pass|and|or|not|is|True|False|None|lambda|async|await)\b/y],
      ["num", /\b\d+(?:\.\d+)?\b/y],
      ["fn", /\b[a-zA-Z_]\w*(?=\s*\()/y],
      ["type", /\b[A-Z][A-Za-z0-9_]*\b/y],
      ["punct", /[{}()[\].,;:+\-*/=<>!&|]+/y],
    ],
    go: [
      ["cmt", /\/\/[^\n]*|\/\*[\s\S]*?\*\//y],
      ["str", /`[^`]*`|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'/y],
      ["kw", /\b(?:package|import|func|return|var|const|type|struct|interface|map|chan|go|defer|if|else|for|range|switch|case|default|break|continue|select|fallthrough|true|false|nil|iota)\b/y],
      ["type", /\b(?:context|error|string|bool|byte|rune|any|int|int8|int16|int32|int64|uint|uint8|uint16|uint32|uint64|float32|float64)\b/y],
      ["num", /\b\d+(?:\.\d+)?\b/y],
      ["fn", /\b[a-zA-Z_]\w*(?=\s*\()/y],
      ["type", /\b[A-Z][A-Za-z0-9_]*\b/y],
      ["punct", /:=|[{}()[\].,;:+\-*/=<>!&|]+/y],
    ],
    php: [
      ["kw", /<\?php\b|\?>/y],
      ["cmt", /\/\/[^\n]*|\/\*[\s\S]*?\*\//y],
      ["str", /"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'/y],
      ["var", /\$[a-zA-Z_]\w*/y],
      ["kw", /\b(?:namespace|use|class|extends|implements|public|protected|private|function|return|new|try|catch|finally|throw|if|elseif|else|foreach|for|while|as|array|fn|void|bool|int|string|float|true|false|null|self|static|parent)\b/y],
      ["num", /\b\d+(?:\.\d+)?\b/y],
      ["fn", /\b[a-zA-Z_]\w*(?=\s*\()/y],
      ["type", /\\?[A-Z][A-Za-z0-9_\\]*/y],
      ["punct", /->|=>|::|[{}()[\].,;:+\-*/=<>!&|?]+/y],
    ],
    yaml: [
      ["cmt", /#[^\n]*/y],
      ["var", /\$\{[^}\n]+\}/y],
      ["str", /"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'/y],
      ["kw", /\b(?:true|false|null|nil|where|and|or)\b/y],
      ["num", /\b\d+(?:\.\d+)?(?:ms|s|m|h|d|MiB|GiB)?\b/y],
      ["punct", /[{}()[\],:=!<>|]+/y],
    ],
    bash: [
      ["str", /"(?:\\.|[^"\\\n])*"|'[^']*'/y],
      ["var", /\$\{[^}\n]+\}|\$\([^)\n]+\)|\$[A-Za-z_]\w*/y],
      ["kw", /\b(?:export|if|then|else|fi|for|do|done)\b/y],
      ["fn", /\b(?:npm|node|pip|go|composer|docker|curl|printf|nc|flask|opentelemetry-instrument|ddtrace-run|date)\b/y],
      ["type", /(?:^|(?<=\s))--?[A-Za-z][\w-]*/y],
      ["num", /\b\d+(?:\.\d+)?\b/y],
      ["punct", /&&|\|\||[|\\;]+/y],
    ],
  };

  function tokenizeEnv(src) {
    var rawLines = src.split("\n");
    var out = [];
    for (var i = 0; i < rawLines.length; i++) {
      var line = rawLines[i];
      if (/^\s*#/.test(line)) {
        out.push('<span class="tok-cmt">' + escapeHtml(line) + "</span>");
        continue;
      }
      var eq = line.indexOf("=");
      if (eq > 0 && /^[A-Za-z_][A-Za-z0-9_]*$/.test(line.slice(0, eq).trim())) {
        var key = line.slice(0, eq);
        var val = line.slice(eq + 1);
        var valHtml = val
          .split(/(\$\{[^}]+\}|<[A-Z0-9_]+>)/g)
          .map(function (seg) {
            if (/^(\$\{[^}]+\}|<[A-Z0-9_]+>)$/.test(seg)) {
              return '<span class="tok-var">' + escapeHtml(seg) + "</span>";
            }
            return seg ? '<span class="tok-str">' + escapeHtml(seg) + "</span>" : "";
          })
          .join("");
        out.push(
          '<span class="tok-key">' +
            escapeHtml(key) +
            '</span><span class="tok-punct">=</span>' +
            valHtml
        );
      } else {
        out.push(escapeHtml(line));
      }
    }
    return out;
  }

  function tokenizeYaml(src) {
    var lines = [""];
    var rawLines = src.split("\n");
    var rules = LANG_PATTERNS.yaml;
    for (var li = 0; li < rawLines.length; li++) {
      if (li > 0) lines.push("");
      var line = rawLines[li];
      var pos = 0;

      // Match YAML key only at line start (after indent or "- ") so URLs like https:// stay plain.
      var keyMatch = /^(\s*(?:-\s+)?)([A-Za-z0-9_./-]+)(:)(?=\s|$)/.exec(line);
      if (keyMatch) {
        if (keyMatch[1]) appendToken(lines, "", keyMatch[1]);
        appendToken(lines, "key", keyMatch[2]);
        appendToken(lines, "punct", keyMatch[3]);
        pos = keyMatch[0].length;
      }

      while (pos < line.length) {
        var matched = false;
        for (var r = 0; r < rules.length; r++) {
          var re = rules[r][1];
          re.lastIndex = pos;
          var m = re.exec(line);
          if (m) {
            appendToken(lines, rules[r][0], m[0]);
            pos += m[0].length;
            matched = true;
            break;
          }
        }
        if (!matched) {
          var start = pos;
          pos++;
          while (pos < line.length) {
            var nextHit = false;
            for (var r2 = 0; r2 < rules.length; r2++) {
              var re2 = rules[r2][1];
              re2.lastIndex = pos;
              if (re2.exec(line)) {
                nextHit = true;
                break;
              }
            }
            if (nextHit) break;
            pos++;
          }
          appendToken(lines, "", line.slice(start, pos));
        }
      }
    }
    return lines;
  }

  function tokenizeBash(src) {
    var lines = [""];
    var rules = LANG_PATTERNS.bash;
    var pos = 0;
    while (pos < src.length) {
      var ch = src[pos];
      var prev = pos > 0 ? src[pos - 1] : "\n";

      // Comments only at start of line or after whitespace (never inside quotes, handled below).
      if (ch === "#" && (prev === "\n" || prev === " " || prev === "\t")) {
        var end = src.indexOf("\n", pos);
        if (end === -1) end = src.length;
        appendToken(lines, "cmt", src.slice(pos, end));
        pos = end;
        continue;
      }

      // Inline env assignment KEY= (start of line or after whitespace)
      if ((prev === "\n" || prev === " " || prev === "\t") && /[A-Z_]/.test(ch)) {
        var envRe = /([A-Z_][A-Z0-9_]*)(=)/y;
        envRe.lastIndex = pos;
        var em = envRe.exec(src);
        if (em) {
          appendToken(lines, "key", em[1]);
          appendToken(lines, "punct", em[2]);
          pos += em[0].length;
          continue;
        }
      }

      var matched = false;
      for (var r = 0; r < rules.length; r++) {
        var re = rules[r][1];
        re.lastIndex = pos;
        var m = re.exec(src);
        if (m) {
          appendToken(lines, rules[r][0], m[0]);
          pos += m[0].length;
          matched = true;
          break;
        }
      }
      if (!matched) {
        appendToken(lines, "", ch);
        pos++;
      }
    }
    return lines;
  }

  function tokenize(src, lang) {
    if (lang === "env") return tokenizeEnv(src);
    if (lang === "yaml") return tokenizeYaml(src);
    if (lang === "bash") return tokenizeBash(src);
    var rules = LANG_PATTERNS[lang];
    if (!rules) {
      return src.split("\n").map(escapeHtml);
    }
    var lines = [""];
    var pos = 0;
    while (pos < src.length) {
      var matched = false;
      for (var r = 0; r < rules.length; r++) {
        var re = rules[r][1];
        re.lastIndex = pos;
        var m = re.exec(src);
        if (m) {
          appendToken(lines, rules[r][0], m[0]);
          pos += m[0].length;
          matched = true;
          break;
        }
      }
      if (!matched) {
        appendToken(lines, "", src[pos]);
        pos++;
      }
    }
    return lines;
  }

  function initCodeBlocks() {
    var nodes = document.querySelectorAll("pre code[data-lang]");
    Array.prototype.forEach.call(nodes, function (code) {
      var lang = (code.getAttribute("data-lang") || "").trim().toLowerCase();
      var raw = code.textContent || "";
      code._rawCode = raw;

      var lines = tokenize(raw, lang);
      var hl = parseHighlightLines(code.getAttribute("data-hl"));
      var hasFocus = hl.count > 0;

      var html = lines
        .map(function (content, idx) {
          var lineNum = idx + 1;
          var cls = "code-line";
          if (hasFocus) {
            cls += hl.set[lineNum] ? " is-hl" : " is-dim";
          }
          return '<span class="' + cls + '">' + content + "</span>";
        })
        .join("");

      code.classList.add("is-highlighted");
      if (hasFocus) {
        code.classList.add("has-focus");
        var block = code.closest(".code-block");
        var header = block ? block.querySelector(".code-block-header") : null;
        var copyBtn = header ? header.querySelector(".code-copy-btn") : null;
        if (header && !header.querySelector(".code-hl-legend")) {
          var legend = document.createElement("span");
          legend.className = "code-hl-legend";
          legend.setAttribute("aria-label", "Highlighted lines show duckparq configuration");
          legend.innerHTML =
            '<span class="code-hl-swatch" aria-hidden="true"></span>duckparq';
          if (copyBtn) {
            header.insertBefore(legend, copyBtn);
          } else {
            header.appendChild(legend);
          }
        }
      }
      code.innerHTML = html;
    });
  }

  function init() {
    initThemeToggle();
    initTabs();
    initCodeBlocks();
    initCopyButtons();
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init);
  } else {
    init();
  }
})();
