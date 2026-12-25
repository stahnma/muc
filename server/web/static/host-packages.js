// The Packages section of a host's page: every package the host last
// reported, with a filter. It is fetched only when opened, since most visits
// to a host page are about its updates, and a full list is a few thousand rows.
(function() {
    const section = document.getElementById('host-packages');
    if (!section) return;
    const hostPath = window.location.pathname.match(/^\/hosts\/([^/]+)\/?$/);
    if (!hostPath) return;
    const hostname = decodeURIComponent(hostPath[1]);

    const countEl = document.getElementById('host-packages-count');
    const statusEl = document.getElementById('host-packages-status');
    const rowsEl = document.getElementById('host-packages-rows');
    const filterEl = document.getElementById('host-packages-filter');
    const tableEl = section.querySelector('.host-packages-scroll');

    // Each row with the lowered text the filter compares against, built once.
    let rows = [];
    let loading = false;
    let loaded = false;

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

    function describe(data) {
        const parts = [];
        if (data.packages.length) {
            const facts = [];
            if (data.manager) facts.push(data.manager);
            if (data.collected_at) facts.push(`as of ${formatAgo(data.collected_at)}`);
            if (facts.length) parts.push(facts.join(' · '));
            if (data.inventory_error) parts.push(`last listing failed: ${data.inventory_error}`);
        } else {
            parts.push(data.detail || data.inventory_error || 'No packages reported');
        }
        statusEl.textContent = parts.join('; ');
        statusEl.title = data.collected_at ? formatFullTimestamp(data.collected_at) : '';
    }

    function render(data) {
        const packages = data.packages || [];
        data.packages = packages;
        rowsEl.innerHTML = packages.map((p) => {
            // rpm fills the source in with the name when there is none, so
            // repeating it would be noise; the filter still matches it.
            const source = p.source && p.source !== p.name ? p.source : '';
            return `<tr><td>${escapeHtml(p.name)}</td><td><code>${escapeHtml(p.evr)}</code></td>` +
                `<td>${escapeHtml(p.arch)}</td><td>${escapeHtml(source)}</td></tr>`;
        }).join('');
        rows = Array.from(rowsEl.children).map((tr, i) => ({
            tr,
            text: `${packages[i].name}\n${packages[i].source || ''}`.toLowerCase(),
        }));
        // A host with nothing listed gets the reason alone, not a filter
        // box over an empty table.
        filterEl.hidden = !packages.length;
        tableEl.hidden = !packages.length;
        describe(data);
        applyFilter();
    }

    function applyFilter() {
        const q = filterEl.value.trim().toLowerCase();
        let shown = 0;
        for (const r of rows) {
            r.tr.hidden = q !== '' && !r.text.includes(q);
            if (!r.tr.hidden) shown++;
        }
        const total = rows.length.toLocaleString();
        countEl.textContent = !rows.length ? ''
            : shown === rows.length ? `(${total})`
            : `(${shown.toLocaleString()} of ${total})`;
    }

    function load() {
        if (loading || loaded) return;
        loading = true;
        statusEl.textContent = 'Loading…';
        fetch(`/api/systems/${encodeURIComponent(hostname)}/packages`)
            .then((res) => res.json().catch(() => ({})).then((body) => ({ res, body })))
            .then(({ res, body }) => {
                if (!res.ok) throw new Error(body.error || `HTTP ${res.status}`);
                loaded = true;
                render(body);
            })
            .catch((err) => {
                // Not marked loaded, so closing and reopening tries again.
                statusEl.textContent = `Could not load packages: ${err.message}`;
            })
            .finally(() => { loading = false; });
    }

    section.addEventListener('toggle', () => {
        if (section.open) load();
    });
    filterEl.addEventListener('input', applyFilter);

    // A link straight to the section, /hosts/<name>#host-packages, opens it.
    if (window.location.hash === '#host-packages') section.open = true;
})();
