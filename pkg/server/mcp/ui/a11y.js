(function (global) {
  'use strict';

  var tooltipSeq = 0;

  function syncPressedState(buttonEl, isPressed) {
    if (!buttonEl) return false;
    var pressed = Boolean(isPressed);
    if (typeof buttonEl.setAttribute === 'function') {
      buttonEl.setAttribute('aria-pressed', pressed ? 'true' : 'false');
    }
    if (buttonEl.classList && typeof buttonEl.classList.toggle === 'function') {
      buttonEl.classList.toggle('active', pressed);
    }
    return pressed;
  }

  function setSegmentedGroupValue(groupEl, attr, value) {
    if (!groupEl || typeof groupEl.querySelectorAll !== 'function') return;
    var buttons = groupEl.querySelectorAll('.seg-btn');
    for (var i = 0; i < buttons.length; i++) {
      var btn = buttons[i];
      var isMatch = typeof btn.getAttribute === 'function' && btn.getAttribute(attr) === value;
      syncPressedState(btn, isMatch);
    }
  }

  function announceLive(el, message, opts) {
    if (!el) return;
    var options = opts || {};
    var role = options.role || (options.politeness === 'assertive' ? 'alert' : 'status');
    var politeness = options.politeness || (role === 'alert' ? 'assertive' : 'polite');
    var atomic = options.atomic !== undefined ? String(Boolean(options.atomic)) : 'true';

    if (typeof el.setAttribute === 'function') {
      el.setAttribute('role', role);
      el.setAttribute('aria-live', politeness);
      el.setAttribute('aria-atomic', atomic);
    }

    if (el._okfLiveTimer) {
      clearTimeout(el._okfLiveTimer);
      el._okfLiveTimer = null;
    }

    var hasHtml = options.html !== undefined && options.html !== null;
    var text = message == null ? '' : String(message);

    // Clear first so screen readers re-announce repeated identical messages.
    el.textContent = '';

    if (!text && !hasHtml) {
      return;
    }

    function applyMessage() {
      el._okfLiveTimer = null;
      if (hasHtml) {
        el.innerHTML = String(options.html);
      } else {
        el.textContent = text;
      }
    }

    if (options.sync === true || typeof setTimeout !== 'function') {
      applyMessage();
      return;
    }

    var delay = typeof options.delay === 'number' ? options.delay : 0;
    el._okfLiveTimer = setTimeout(applyMessage, delay);
  }

  function addDescribedBy(el, token) {
    if (!el || !token || typeof el.getAttribute !== 'function' || typeof el.setAttribute !== 'function') return;
    var current = (el.getAttribute('aria-describedby') || '').trim();
    var parts = current ? current.split(/\s+/) : [];
    if (parts.indexOf(token) === -1) {
      parts.push(token);
      el.setAttribute('aria-describedby', parts.join(' '));
    }
  }

  function removeDescribedBy(el, token) {
    if (!el || !token || typeof el.getAttribute !== 'function') return;
    var current = (el.getAttribute('aria-describedby') || '').trim();
    if (!current) return;
    var parts = current.split(/\s+/).filter(function (p) { return p && p !== token; });
    if (parts.length > 0 && typeof el.setAttribute === 'function') {
      el.setAttribute('aria-describedby', parts.join(' '));
    } else if (typeof el.removeAttribute === 'function') {
      el.removeAttribute('aria-describedby');
    } else if (typeof el.setAttribute === 'function') {
      el.setAttribute('aria-describedby', '');
    }
  }

  function createAccessibleTooltip(tooltipEl, containerEl, opts) {
    var options = opts || {};
    var hideDelayMs = typeof options.hideDelayMs === 'number' ? options.hideDelayMs : 120;
    var activeTrigger = null;
    var hideTimer = null;
    var hoveringTooltip = false;
    var destroyed = false;

    var tooltipId = '';
    if (tooltipEl) {
      if (typeof tooltipEl.setAttribute === 'function') {
        tooltipEl.setAttribute('role', 'tooltip');
      }
      tooltipId = tooltipEl.id || (typeof tooltipEl.getAttribute === 'function' ? tooltipEl.getAttribute('id') : '') || '';
      if (!tooltipId) {
        tooltipSeq++;
        tooltipId = 'okf-tooltip-' + tooltipSeq;
        tooltipEl.id = tooltipId;
        if (typeof tooltipEl.setAttribute === 'function') {
          tooltipEl.setAttribute('id', tooltipId);
        }
      }
    }

    function clearHideTimer() {
      if (hideTimer) {
        clearTimeout(hideTimer);
        hideTimer = null;
      }
    }

    function position(triggerEl, ev) {
      if (!tooltipEl || !containerEl || typeof containerEl.getBoundingClientRect !== 'function') return;
      var rect = containerEl.getBoundingClientRect();
      var x = 14;
      var y = 42;
      if (ev && typeof ev.clientX === 'number' && typeof ev.clientY === 'number') {
        x = ev.clientX - rect.left + 12;
        y = ev.clientY - rect.top + 12;
      } else if (triggerEl && typeof triggerEl.getBoundingClientRect === 'function') {
        var tRect = triggerEl.getBoundingClientRect();
        x = (tRect.left - rect.left) + (tRect.width / 2) + 8;
        y = (tRect.bottom - rect.top) + 8;
      }
      var maxLeft = Math.max(8, rect.width - 248);
      var maxTop = Math.max(8, rect.height - 60);
      if (tooltipEl.style) {
        tooltipEl.style.left = Math.max(8, Math.min(maxLeft, x)) + 'px';
        tooltipEl.style.top = Math.max(8, Math.min(maxTop, y)) + 'px';
      }
    }

    function hide(force) {
      clearHideTimer();
      if (!force && hoveringTooltip) return;
      if (force) hoveringTooltip = false;
      if (tooltipEl) tooltipEl.hidden = true;
      if (activeTrigger) {
        removeDescribedBy(activeTrigger, tooltipId);
        activeTrigger = null;
      }
    }

    function scheduleHide() {
      clearHideTimer();
      if (hoveringTooltip) return;
      if (hideDelayMs <= 0 || typeof setTimeout !== 'function') {
        hide(false);
        return;
      }
      hideTimer = setTimeout(function () {
        hideTimer = null;
        hide(false);
      }, hideDelayMs);
    }

    function show(triggerEl, contentHtml, ev) {
      if (destroyed || !tooltipEl) return;
      clearHideTimer();
      if (activeTrigger && activeTrigger !== triggerEl) {
        removeDescribedBy(activeTrigger, tooltipId);
      }
      activeTrigger = triggerEl || null;
      if (activeTrigger && tooltipId) {
        addDescribedBy(activeTrigger, tooltipId);
      }
      tooltipEl.innerHTML = contentHtml == null ? '' : String(contentHtml);
      tooltipEl.hidden = false;
      position(triggerEl, ev);
    }

    function onTooltipMouseEnter() {
      hoveringTooltip = true;
      clearHideTimer();
    }

    function onTooltipMouseLeave() {
      hoveringTooltip = false;
      scheduleHide();
    }

    function onKeyDown(ev) {
      if (!ev || (ev.key !== 'Escape' && ev.key !== 'Esc')) return;
      if (tooltipEl && !tooltipEl.hidden) {
        hide(true);
      }
    }

    var keyTarget = (typeof document !== 'undefined' && document && typeof document.addEventListener === 'function')
      ? document
      : (global && typeof global.addEventListener === 'function' ? global : null);

    if (tooltipEl && typeof tooltipEl.addEventListener === 'function') {
      tooltipEl.addEventListener('mouseenter', onTooltipMouseEnter);
      tooltipEl.addEventListener('mouseleave', onTooltipMouseLeave);
    }
    if (keyTarget) {
      keyTarget.addEventListener('keydown', onKeyDown);
    }

    function bindTrigger(triggerEl, getContent) {
      if (!triggerEl || typeof triggerEl.addEventListener !== 'function') return;
      function resolveContent() {
        return typeof getContent === 'function' ? getContent() : getContent;
      }
      triggerEl.addEventListener('mouseenter', function (ev) {
        show(triggerEl, resolveContent(), ev);
      });
      triggerEl.addEventListener('mousemove', function (ev) {
        if (activeTrigger === triggerEl && tooltipEl && !tooltipEl.hidden) {
          position(triggerEl, ev);
        }
      });
      triggerEl.addEventListener('mouseleave', function () {
        scheduleHide();
      });
      triggerEl.addEventListener('focus', function () {
        show(triggerEl, resolveContent(), null);
      });
      triggerEl.addEventListener('blur', function () {
        hide(true);
      });
    }

    function destroy() {
      destroyed = true;
      hide(true);
      if (tooltipEl && typeof tooltipEl.removeEventListener === 'function') {
        tooltipEl.removeEventListener('mouseenter', onTooltipMouseEnter);
        tooltipEl.removeEventListener('mouseleave', onTooltipMouseLeave);
      }
      if (keyTarget && typeof keyTarget.removeEventListener === 'function') {
        keyTarget.removeEventListener('keydown', onKeyDown);
      }
    }

    return {
      show: show,
      hide: hide,
      position: position,
      bindTrigger: bindTrigger,
      destroy: destroy,
      isOpen: function () { return Boolean(tooltipEl && !tooltipEl.hidden); },
    };
  }

  var api = {
    syncPressedState: syncPressedState,
    setSegmentedGroupValue: setSegmentedGroupValue,
    announceLive: announceLive,
    createAccessibleTooltip: createAccessibleTooltip,
  };

  global.OKFA11y = api;

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = api;
  }
})(typeof window !== 'undefined' ? window : globalThis);
