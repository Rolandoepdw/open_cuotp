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
    var rendered = raw.replace(/\{code\}/g, "000000").replace(/\{minutes\}/g, "5");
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
      var leftover = rendered.replace(/000000/g, "").replace(/5/g, "");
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

  document.addEventListener("DOMContentLoaded", function () {
    initToasts();
    initCopyButtons();
    initConfirms();
    initTemplatePreviews();
    initCostPreview();
  });
})();
