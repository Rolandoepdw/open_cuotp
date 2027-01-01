// OpenCuOTP dashboard interactions. No dependencies; CSP-friendly (external file).
(function () {
  "use strict";

  // --- Toasts ---------------------------------------------------------------
  function initToasts() {
    document.querySelectorAll("[data-toast]").forEach(function (toast) {
      var close = toast.querySelector("[data-toast-close]");
      function dismiss() {
        if (toast.classList.contains("is-leaving")) return;
        toast.classList.add("is-leaving");
        window.setTimeout(function () { toast.remove(); }, 260);
      }
      if (close) close.addEventListener("click", dismiss);
      var lifetime = toast.classList.contains("toast-err") ? 10000 : 6000;
      window.setTimeout(dismiss, lifetime);
    });
  }

  // --- Copy to clipboard ----------------------------------------------------
  function initCopyButtons() {
    document.querySelectorAll("[data-copy-target]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var target = document.querySelector(btn.getAttribute("data-copy-target"));
        if (!target) return;
        var text = (target.textContent || "").trim();
        var original = btn.innerHTML;
        function done(ok) {
          btn.classList.toggle("is-copied", ok);
          var label = btn.querySelector(".copy-label");
          if (label) {
            label.textContent = ok ? "Copiado" : "No se pudo copiar";
          } else {
            btn.textContent = ok ? "Copiado" : "No se pudo copiar";
          }
          window.setTimeout(function () {
            btn.classList.remove("is-copied");
            btn.innerHTML = original;
          }, 1600);
        }
        if (navigator.clipboard && window.isSecureContext) {
          navigator.clipboard.writeText(text).then(function () { done(true); }, function () { done(false); });
        } else {
          var ta = document.createElement("textarea");
          ta.value = text;
          ta.setAttribute("readonly", "");
          ta.style.position = "fixed";
          ta.style.opacity = "0";
          document.body.appendChild(ta);
          ta.select();
          var ok = false;
          try { ok = document.execCommand("copy"); } catch (e) { ok = false; }
          document.body.removeChild(ta);
          done(ok);
        }
      });
    });
  }

  // --- Confirmations --------------------------------------------------------
  function initConfirms() {
    document.querySelectorAll("form[data-confirm-form]").forEach(function (form) {
      form.addEventListener("submit", function (ev) {
        var msg = form.getAttribute("data-confirm-form") || "¿Continuar?";
        if (!window.confirm(msg)) {
          ev.preventDefault();
        }
      });
    });
    document.querySelectorAll("button[data-confirm], a[data-confirm]").forEach(function (el) {
      el.addEventListener("click", function (ev) {
        var msg = el.getAttribute("data-confirm") || "¿Continuar?";
        if (!window.confirm(msg)) {
          ev.preventDefault();
          ev.stopPropagation();
        }
      });
    });
  }

  // --- SMS template live preview -------------------------------------------
  var GSM7_BASIC = /^[@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !"#¤%&'()*+,\-./0-9:;<=>?¡A-ZÄÖÑÜ§¿a-zäöñüà]*$/;

  function firstInvalidChar(text) {
    for (var i = 0; i < text.length; i++) {
      var ch = text.charAt(i);
      if (!GSM7_BASIC.test(ch)) return ch;
    }
    return "";
  }

  function renderTemplatePreview(form) {
    var bodyInput = form.querySelector("[data-tpl-body]");
    if (!bodyInput) return;
    var bubble = form.querySelector("[data-tpl-preview]");
    var countEl = form.querySelector("[data-tpl-count]");
    var warnEl = form.querySelector("[data-tpl-warn]");
    var raw = bodyInput.value || "";
    // Preview with the real effective values for this app (code digits and TTL
    // minutes); server validation uses the same effective values.
    var digits = parseInt(form.getAttribute("data-tpl-digits") || "6", 10);
    if (!(digits >= 4 && digits <= 8)) digits = 6;
    var minutes = parseInt(form.getAttribute("data-tpl-minutes") || "5", 10);
    if (!(minutes >= 1 && minutes <= 60)) minutes = 5;
    var codeSample = new Array(digits + 1).join("0");
    var rendered = raw.replace(/\{code\}/g, codeSample).replace(/\{minutes\}/g, String(minutes));
    if (!raw.trim()) {
      if (bubble) bubble.textContent = "";
      if (countEl) {
        countEl.textContent = "";
        countEl.classList.remove("is-over");
      }
      if (warnEl) {
        warnEl.textContent = "";
        warnEl.classList.remove("is-visible");
      }
      return;
    }
    if (bubble) bubble.textContent = rendered;
    if (countEl) countEl.textContent = rendered.length + " / 160";
    if (warnEl) {
      var message = "";
      var leftover = raw.replace(/\{code\}/g, "").replace(/\{minutes\}/g, "");
      if (raw.indexOf("{code}") === -1) {
        message = "Falta {code}: el SMS no llevaría el código.";
      } else if (leftover.indexOf("{") !== -1 || leftover.indexOf("}") !== -1) {
        message = "Solo se permiten los marcadores {code} y {minutes}.";
      } else if (firstInvalidChar(rendered)) {
        message = "Carácter no válido para GSM-7: «" + firstInvalidChar(rendered) + "».";
      } else if (rendered.length > 160) {
        message = "Ocupa " + rendered.length + " caracteres; el máximo es 160.";
      }
      warnEl.textContent = message;
      warnEl.classList.toggle("is-visible", message !== "");
      if (countEl) countEl.classList.toggle("is-over", rendered.length > 160);
    }
  }

  function initTemplatePreviews() {
    document.querySelectorAll("form[data-tpl-form]").forEach(function (form) {
      var body = form.querySelector("[data-tpl-body]");
      if (body) {
        body.addEventListener("input", function () { renderTemplatePreview(form); });
      }
      renderTemplatePreview(form);
    });
  }

  // --- Cost preview in settings --------------------------------------------
  function parseDecimalInput(value) {
    var cleaned = String(value || "").trim().replace(",", ".");
    if (cleaned === "") return NaN;
    var n = Number(cleaned);
    return isFinite(n) ? n : NaN;
  }

  function formatFixed(n) {
    return (Math.round(n * 100) / 100).toFixed(2);
  }

  function initCostPreview() {
    var saldoInput = document.querySelector("[data-cost-saldo]");
    var cupInput = document.querySelector("[data-cost-cup]");
    var out = document.querySelector("[data-cost-preview]");
    if (!saldoInput || !cupInput || !out) return;
    function update() {
      var saldo = parseDecimalInput(saldoInput.value);
      var cup = parseDecimalInput(cupInput.value);
      if (isNaN(saldo) || isNaN(cup)) {
        out.textContent = "Escribe un precio en saldo y un valor en CUP para ver el costo por SMS.";
        return;
      }
      out.textContent = "1 SMS = " + formatFixed(saldo) + " saldo = " + formatFixed(saldo * cup) + " CUP";
    }
    saldoInput.addEventListener("input", update);
    cupInput.addEventListener("input", update);
    update();
  }

  // --- Live SIM cards guard ------------------------------------------------
  // Polling must not wipe a SIM form while the admin is editing it.
  window.canRefreshSims = function () {
    var region = document.getElementById("sims-live");
    if (!region) return false;
    if (region.getAttribute("data-dirty") === "1") return false;
    var active = document.activeElement;
    if (active && region.contains(active) && /^(INPUT|TEXTAREA|SELECT|BUTTON)$/.test(active.tagName)) {
      return false;
    }
    return true;
  };

  // Pairing panel: while a one-time code/QR is displayed keep it on screen
  // until its expiry; otherwise refresh live so pairing/token status is current.
  window.canRefreshPairing = function () {
    var region = document.getElementById("pairing-live");
    if (!region) return false;
    if (region.getAttribute("data-code-lock") !== "1") return true;
    var until = parseInt(region.getAttribute("data-code-until") || "0", 10);
    if (Date.now() < until) return false;
    region.removeAttribute("data-code-lock");
    return true;
  };

  function initSimsLiveGuard() {
    function markDirty(ev) {
      var region = document.getElementById("sims-live");
      if (region && ev.target && region.contains(ev.target)) {
        region.setAttribute("data-dirty", "1");
      }
    }
    document.addEventListener("input", markDirty);
    document.addEventListener("change", markDirty);
    document.addEventListener("submit", function (ev) {
      var region = document.getElementById("sims-live");
      if (region && ev.target && region.contains(ev.target)) {
        region.removeAttribute("data-dirty");
      }
    });
    // htmx cancels the request when the event is prevented, so a focused or
    // dirty SIM form is never wiped by the 5s poll.
    document.addEventListener("htmx:beforeRequest", function (ev) {
      var elt = ev.detail && ev.detail.elt;
      if (elt && elt.id === "sims-live" && !window.canRefreshSims()) {
        ev.preventDefault();
      }
      if (elt && elt.id === "pairing-live" && !window.canRefreshPairing()) {
        ev.preventDefault();
      }
    });
  }

  document.addEventListener("DOMContentLoaded", function () {
    initToasts();
    initCopyButtons();
    initConfirms();
    initTemplatePreviews();
    initCostPreview();
    initSimsLiveGuard();
  });
})();
