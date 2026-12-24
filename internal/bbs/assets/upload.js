// PASTEBIN upload page. Served from the BBS under a strict CSP (no inline
// script), so everything the page needs comes from body data attributes.
"use strict";
(function () {
    var maxBytes = parseInt(document.body.getAttribute("data-max-bytes"), 10) || 0;
    var maxMB = document.body.getAttribute("data-max-mb");
    var $ = function (id) { return document.getElementById(id); };
    var drop = $("drop"), input = $("file"), chosen = $("chosen"), preview = $("preview");
    var send = $("send"), other = $("other"), progress = $("progress"), message = $("message");
    var done = $("done"), linkBox = $("link"), copy = $("copy"), pick = $("pick"), desc = $("desc");
    var file = null, previewURL = null, busy = false, finished = false;

    function say(text, isError) {
        message.textContent = text || "";
        message.className = isError ? "error" : "";
    }

    function human(n) {
        if (n >= 1048576) return (n / 1048576).toFixed(1) + " MB";
        if (n >= 1024) return (n / 1024).toFixed(1) + " KB";
        return n + " B";
    }

    // choose takes a File from the picker, a drop or the clipboard.
    function choose(f) {
        if (busy || finished || !f) return;
        if (f.size === 0) { say("That file is empty.", true); return; }
        if (maxBytes && f.size > maxBytes) {
            say("That file is " + human(f.size) + "; the limit is " + maxMB + " MB.", true);
            return;
        }
        file = f;
        say("");
        $("name").textContent = f.name || "pasted file";
        $("size").textContent = "(" + human(f.size) + ")";
        if (previewURL) { URL.revokeObjectURL(previewURL); previewURL = null; }
        if (/^image\/(png|jpeg|gif|webp)$/.test(f.type)) {
            previewURL = URL.createObjectURL(f);
            preview.src = previewURL;
            preview.hidden = false;
        } else {
            preview.hidden = true;
            preview.removeAttribute("src");
        }
        chosen.hidden = false;
        send.disabled = false;
    }

    input.addEventListener("change", function () { choose(input.files[0]); input.value = ""; });
    drop.addEventListener("click", function (e) {
        if (e.target.tagName !== "LABEL") input.click();
    });
    drop.addEventListener("keydown", function (e) {
        if (e.key === "Enter" || e.key === " ") { e.preventDefault(); input.click(); }
    });
    ["dragenter", "dragover"].forEach(function (ev) {
        drop.addEventListener(ev, function (e) { e.preventDefault(); drop.classList.add("over"); });
    });
    ["dragleave", "drop"].forEach(function (ev) {
        drop.addEventListener(ev, function () { drop.classList.remove("over"); });
    });
    drop.addEventListener("drop", function (e) {
        e.preventDefault();
        if (e.dataTransfer && e.dataTransfer.files.length) choose(e.dataTransfer.files[0]);
    });
    // Ctrl-V / Cmd-V anywhere on the page: the first file on the clipboard
    // (a screenshot arrives as image/png).
    document.addEventListener("paste", function (e) {
        var items = (e.clipboardData && e.clipboardData.items) || [];
        for (var i = 0; i < items.length; i++) {
            if (items[i].kind === "file") {
                var f = items[i].getAsFile();
                if (f) {
                    e.preventDefault();
                    if (!f.name || f.name === "image.png") {
                        f = new File([f], "pasted-image." + (f.type.split("/")[1] || "bin"), { type: f.type });
                    }
                    choose(f);
                    return;
                }
            }
        }
    });
    other.addEventListener("click", function () { if (!busy) input.click(); });

    send.addEventListener("click", function () {
        if (!file || busy || finished) return;
        // The BBS keeps printable ASCII only (its terminals show nothing
        // else), so say so here rather than have characters vanish.
        var text = desc.value.trim();
        if (text.length > 60) { say("The description is longer than 60 characters.", true); return; }
        if (/[^\x20-\x7e]/.test(text)) {
            say("Use plain letters, digits and punctuation in the description (no accents or emoji).", true);
            return;
        }
        busy = true;
        desc.disabled = true;
        send.disabled = other.disabled = true;
        progress.hidden = false;
        progress.value = 0;
        say("Uploading...");
        var xhr = new XMLHttpRequest();
        xhr.open("POST", window.location.pathname);
        xhr.setRequestHeader("Content-Type", "application/octet-stream");
        xhr.setRequestHeader("X-Paste-Filename", encodeURIComponent(file.name || "pasted file"));
        if (text) xhr.setRequestHeader("X-Paste-Description", encodeURIComponent(text));
        xhr.upload.addEventListener("progress", function (e) {
            if (e.lengthComputable) progress.value = Math.round(100 * e.loaded / e.total);
        });
        xhr.addEventListener("load", function () {
            busy = false;
            progress.hidden = true;
            if (xhr.status === 201) {
                var res = {};
                try { res = JSON.parse(xhr.responseText); } catch (err) { res = {}; }
                finished = true;
                pick.hidden = true;
                chosen.hidden = true;
                done.hidden = false;
                linkBox.value = res.link || "";
                say("Uploaded " + (res.filename || "") + ".");
                linkBox.focus();
                linkBox.select();
                return;
            }
            send.disabled = other.disabled = desc.disabled = false;
            say((xhr.responseText || "Upload failed.").trim(), true);
            if (xhr.status === 404 || xhr.status === 410) {
                finished = true;
                send.disabled = other.disabled = true;
            }
        });
        xhr.addEventListener("error", function () {
            busy = false;
            progress.hidden = true;
            send.disabled = other.disabled = desc.disabled = false;
            say("The connection failed. Try again.", true);
        });
        xhr.send(file);
    });

    copy.addEventListener("click", function () {
        var text = linkBox.value;
        var fallback = function () {
            linkBox.focus();
            linkBox.select();
            try { document.execCommand("copy"); say("Link copied."); }
            catch (err) { say("Select the link and copy it.", true); }
        };
        if (navigator.clipboard && window.isSecureContext) {
            navigator.clipboard.writeText(text).then(function () { say("Link copied."); }, fallback);
        } else {
            fallback();
        }
    });
})();
