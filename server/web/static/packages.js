// The packages page: which hosts have a package installed, and at which
// version. The server searches the last inventory each host sent; this page
// only asks and draws, so the API and the page cannot disagree.
(function() {
    // Long enough that typing "openssl" asks once, not seven times.
    const DEBOUNCE_MS = 250;
    // One letter matches nearly every package on every host; the answer
    // would be the 200-row cap and say nothing.
    const MIN_QUERY = 2;

    const input = document.getElementById('pkg-query');
    const statusEl = document.getElementById('pkg-status');
    const resultsEl = document.getElementById('pkg-results');
    const noInvEl = document.getElementById('pkg-no-inventory');

    // Responses can come back out of order; only the newest request may
    // draw, so a slow "op" cannot overwrite the answer for "openssl".
    let requestSeq = 0;
    let debounceTimer = null;

    function escapeHtml(text) {
        return String(text == null ? '' : text)
            .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
            .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
    }

    // The same format the dashboard's tooltips use.
    function formatFullTimestamp(iso) {
        const date = new Date(iso);
        if (isNaN(date)) return iso || '';
        const months = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
        const pad = (n) => String(n).padStart(2, '0');
        return `${pad(date.getUTCDate())} ${months[date.getUTCMonth()]} ${date.getUTCFullYear()} ` +
            `${pad(date.getUTCHours())}:${pad(date.getUTCMinutes())}:${pad(date.getUTCSeconds())} UTC`;
    }

    function formatAgo(iso) {
        const seconds = Math.floor((Date.now() - Date.parse(iso)) / 1000);
        if (isNaN(seconds)) return '';
        if (seconds < 60) return 'just now';
        const units = [['year', 31536000], ['month', 2592000], ['week', 604800], ['day', 86400], ['hour', 3600], ['minute', 60]];
        for (const [name, size] of units) {
            const n = Math.floor(seconds / size);
            if (n >= 1) return `${n} ${name}${n === 1 ? '' : 's'} ago`;
        }
        return 'just now';
    }

    function plural(n, word) {
        return `${n.toLocaleString()} ${word}${n === 1 ? '' : 's'}`;
    }

    // What to say about a host with nothing searchable when the server gave
    // no sentence of its own (a failed listing with no error text).
    const STATE_FALLBACK = {
        unsupported: 'no rpm or dpkg package manager',
        failed: 'listing packages failed',
        pending: 'inventory not received yet',
        not_reported: 'client does not report packages',
    };

    function hostItem(h) {
        let html = `<li><a href="/hosts/${encodeURIComponent(h.hostname)}">${escapeHtml(h.hostname)}</a>`;
        if (h.os) html += ` <span class="pkg-os">${escapeHtml(h.os)}</span>`;
        if (h.pending_update) html += ` <span class="pkg-pending">update: ${escapeHtml(h.pending_update)}</span>`;
        if (h.stale) {
            html += ` <span class="pkg-stale" title="${escapeHtml(formatFullTimestamp(h.collected_at))}">as of ${escapeHtml(formatAgo(h.collected_at))}</span>`;
        }
        return html + '</li>';
    }

    function versionRow(v) {
        const hosts = v.hosts || [];
        return `<tr>
            <td><code>${escapeHtml(v.evr)}</code></td>
            <td>${escapeHtml(v.arch)}</td>
            <td><details><summary>${escapeHtml(plural(v.count, 'host'))}</summary>
                <ul class="pkg-hosts">${hosts.map(hostItem).join('')}</ul></details></td>
        </tr>`;
    }

    function packageBlock(p) {
        const source = p.source && p.source !== p.name
            ? ` <span class="pkg-source">from ${escapeHtml(p.source)}</span>`
            : '';
        return `<section class="pkg-block">
            <h2>${escapeHtml(p.name)}${source}</h2>
            <table class="pkg-table">
                <thead><tr><th>Version</th><th>Arch</th><th>Hosts</th></tr></thead>
                <tbody>${(p.versions || []).map(versionRow).join('')}</tbody>
            </table>
        </section>`;
    }

    function renderNoInventory(list) {
        if (!list || !list.length) {
            noInvEl.textContent = '';
            noInvEl.hidden = true;
            return;
        }
        const parts = list.map((h) => `${h.hostname} (${h.detail || STATE_FALLBACK[h.state] || h.state})`);
        noInvEl.textContent = `Not searched: ${parts.join(', ')}.`;
        noInvEl.hidden = false;
    }

    function render(data) {
        const packages = data.packages || [];
        resultsEl.innerHTML = packages.map(packageBlock).join('');
        renderNoInventory(data.no_inventory);

        if (!packages.length) {
            statusEl.textContent = 'No installed package matches';
        } else if (data.truncated) {
            statusEl.textContent = `Showing the first ${packages.length} matches; narrow the search`;
        } else {
            const hosts = new Set();
            for (const p of packages) {
                for (const v of p.versions || []) {
                    for (const h of v.hosts || []) hosts.add(h.hostname);
                }
            }
            statusEl.textContent = `${plural(packages.length, 'package')} on ${plural(hosts.size, 'host')}`;
        }
    }

    function clear() {
        resultsEl.innerHTML = '';
        statusEl.textContent = '';
        renderNoInventory([]);
    }

    function search(q) {
        const seq = ++requestSeq;
        if (q.length < MIN_QUERY) {
            clear();
            return;
        }
        statusEl.textContent = 'Searching…';
        fetch('/api/packages?q=' + encodeURIComponent(q))
            .then((res) => res.json().catch(() => ({})).then((body) => ({ res, body })))
            .then(({ res, body }) => {
                if (seq !== requestSeq) return;
                if (!res.ok) throw new Error(body.error || `HTTP ${res.status}`);
                render(body);
            })
            .catch((err) => {
                if (seq !== requestSeq) return;
                resultsEl.innerHTML = '';
                renderNoInventory([]);
                statusEl.textContent = err.message;
            });
    }

    // The query lives in the address so a search can be bookmarked or sent,
    // without a history entry per keystroke.
    function remember(q) {
        history.replaceState(null, '', q ? '?q=' + encodeURIComponent(q) : location.pathname);
    }

    input.addEventListener('input', () => {
        clearTimeout(debounceTimer);
        debounceTimer = setTimeout(() => {
            const q = input.value.trim();
            remember(q);
            search(q);
        }, DEBOUNCE_MS);
    });

    const initial = (new URLSearchParams(location.search).get('q') || '').trim();
    if (initial) {
        input.value = initial;
        search(initial);
    }
})();
