// Injected on iOS right after remote-shim.js and BEFORE native-shim.js.
// Adds native iOS clipboard (UIPasteboard), Export Logs (.zip via Share Sheet),
// UI scale support, and native JSON backup download support.
(function () {
    'use strict';
    if (!window.ksu || !window.MV_REMOTE) return;
    var xhr = window.MV_REMOTE.xhr;

    // Native iOS clipboard -> native-shim.js will automatically bind navigator.clipboard to these.
    window.ksu.readClipboard = function () {
        var r = xhr('GET', '/api/clipboard', null, false);
        return r && r.ok ? String(r.text || '') : '';
    };
    window.ksu.writeClipboard = function (text) {
        xhr('POST', '/api/clipboard', { text: String(text == null ? '' : text) }, false);
    };

    // Native Export Logs (creates a zip in App Group temp and opens iOS Share Sheet).
    window.ksu.exportLogs = function (filesJson, cbName) {
        var cb = window[cbName];
        if (typeof cb !== 'function') return;
        var files = {};
        try { files = JSON.parse(filesJson || '{}'); } catch (e) { cb(1, '', 'bad json'); return; }
        xhr('POST', '/api/export/logs', { files: files }, true, function (r) {
            if (r && r.ok) cb(0, String(r.path || 'MagicV2Ray-logs.zip'), '');
            else cb(1, '', String((r && r.error) || 'export failed'));
        });
    };

    // UI scale helper used by appsettings.js.
    window.ksu.applyUiScale = function (scale) {
        var n = parseFloat(scale);
        if (!isNaN(n) && n >= 0.7 && n <= 1.5) {
            document.documentElement.style.zoom = String(n);
        }
    };

    // Intercept Blob <a download="..."> clicks (e.g., settings backup JSON) and send to iOS Share Sheet.
    document.addEventListener('click', function (ev) {
        var a = ev.target && ev.target.closest ? ev.target.closest('a[download]') : null;
        if (!a || !a.href || a.href.indexOf('blob:') !== 0) return;
        var filename = a.getAttribute('download') || 'magicv2ray-export.json';
        ev.preventDefault();
        fetch(a.href).then(function (res) { return res.text(); }).then(function (content) {
            xhr('POST', '/api/export/file', { name: filename, content: content }, true, function () { });
        }).catch(function () { });
    }, true);
})();
