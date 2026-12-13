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
        var text = code.textContent || "";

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

  function init() {
    initThemeToggle();
    initTabs();
    initCopyButtons();
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init);
  } else {
    init();
  }
})();
