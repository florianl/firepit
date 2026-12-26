// Helpers of the firepit web UI that neither touch the DOM nor d3, so they
// can be unit tested without a browser: see ../web_test.

// frameTypeColor returns the color of a frame of the given
// profile.frame.type, or null for unknown types. saturation, between 0 and
// 1, varies the color slightly.
export function frameTypeColor(frameType, saturation) {
    const c = (b, r) => b + Math.round(r * saturation);
    switch (frameType) {
        case 'kernel': return `rgb(${c(163,75)},${c(195,49)},${c(72,149)})`;
        case 'native': return `rgb(${c(200,55)},${c(50,80)},${c(50,80)})`;
        case 'cpython': return `rgb(${c(91,126)},${c(156,76)},${c(221,26)})`;
        case 'jvm':    return `rgb(${c(50,60)},${c(200,55)},${c(50,60)})`;
        case 'dotnet': return `rgb(${c(150,55)},${c(50,80)},${c(200,40)})`;
        case 'v8js':   return `rgb(${c(175,55)},${c(175,55)},${c(50,20)})`;
        case 'ruby':   return `rgb(${c(190,65)},${c(90,65)},0)`;
        case 'perl':   return `rgb(${c(50,60)},${c(165,55)},${c(165,55)})`;
        case 'php':    return `rgb(${c(119,40)},${c(123,40)},${c(179,40)})`;
        case 'beam':   return `rgb(${c(220,35)},${c(120,50)},${c(80,40)})`;
        case 'go':     return `rgb(${c(0,50)},${c(173,45)},${c(196,40)})`;
        case 'rust':   return `rgb(${c(183,50)},${c(65,40)},${c(14,25)})`;
        case 'luajit': return `rgb(${c(0,50)},${c(160,50)},${c(210,40)})`;
        case 'cuda':   return `rgb(${c(118,60)},${c(185,50)},${c(0,40)})`;
        case 'virtual': return `rgb(${c(150,40)},${c(155,40)},${c(165,40)})`;
        default:       return null;
    }
}

// nameSaturation derives a value between 0 and 1 from the start of a
// function name. It reproduces the name hash of d3-flame-graph, so frames of
// the same function get the same shade.
export function nameSaturation(name) {
    const sym = (name || '').split('(')[0];
    let sum = 0, weight = 0, w = 1;
    for (let i = 0; i < sym.length && i <= 6; i++) {
        sum += w * (sym.charCodeAt(i) % 10);
        weight += 9 * w;
        w *= 0.7;
    }
    return weight > 0 ? sum / weight : 0;
}

// frameColor returns the color of a frame, or null if its frame type is
// unset or unknown.
export function frameColor(frameType, name) {
    if (!frameType) return null;
    return frameTypeColor(frameType, nameSaturation(name));
}

// frameLabel returns the description of a frame. fraction is the share of
// the frame in all samples, between 0 and 1.
export function frameLabel(name, fraction, samples, filename) {
    const base = name + ' (' + (100 * fraction).toFixed(3) + '%, ' + samples + ' samples)';
    return filename ? base + ' — ' + filename : base;
}

// toQuery returns the query string of params, including the leading
// question mark, or the empty string if there are no parameters.
export function toQuery(params) {
    const qs = params.toString();
    return qs ? '?' + qs : '';
}

// sanitizeId returns str with all characters not valid in an element id replaced.
export function sanitizeId(str) {
    return String(str).replace(/[^A-Za-z0-9_-]/g, '_');
}

// hasData reports whether a flame graph has any frames.
export function hasData(root) {
    return Boolean(root && root.children && root.children.length > 0);
}

// hasHeatMapData reports whether a heatmap covers at least one second.
export function hasHeatMapData(d) {
    return Boolean(d && d.numSeconds > 0);
}

// hasSpectrogramData reports whether a spectrogram has at least one bucket.
export function hasSpectrogramData(d) {
    return Boolean(d && d.numBuckets > 0);
}

// spectrogramLayout stacks the category headers and expanded rows vertically.
export function spectrogramLayout(categories, collapsed, headerH, rowH, catGap) {
    let y = 0;
    const headers = [];
    const rows = [];
    categories.forEach(cat => {
        const isCollapsed = collapsed.has(cat.key);
        headers.push({ key: cat.key, count: cat.rows.length, collapsed: isCollapsed, y });
        y += headerH;
        if (!isCollapsed) {
            cat.rows.forEach(row => {
                rows.push({ key: cat.key, row, y });
                y += rowH;
            });
        }
        y += catGap;
    });
    return { headers, rows, height: y };
}

// hasSandwichData reports whether a sandwich view has any functions.
export function hasSandwichData(d) {
    return Boolean(d && d.functions && d.functions.length > 0);
}

// heatMapCells returns the non-zero cells of a heatmap as {xi, yi, v}, with
// xi the second and yi the sub-bucket.
export function heatMapCells(d) {
    const cells = [];
    for (let xi = 0; xi < d.numSeconds; xi++) {
        for (let yi = 0; yi < d.numSubBuckets; yi++) {
            const v = d.cells[xi * d.numSubBuckets + yi];
            if (v > 0) cells.push({ xi, yi, v });
        }
    }
    return cells;
}

// wrapText splits text into lines of at most maxChars characters, breaking
// after or before '.', '_' and '-'. Longer pieces get a line of their own.
export function wrapText(text, maxChars) {
    if (text.length <= maxChars) return [text];

    const lines = [];
    let currentLine = '';
    for (const word of text.split(/([._-])/)) {
        if ((currentLine + word).length <= maxChars) {
            currentLine += word;
        } else {
            if (currentLine) lines.push(currentLine);
            currentLine = word;
        }
    }
    if (currentLine) lines.push(currentLine);
    return lines;
}

// formatTime rounds value to an integer string. It does not format units.
export function formatTime(value) {
    return Math.round(value).toString();
}

// sortSandwichFunctions sorts functions in place by column: 'name', 'self'
// or anything else for the total.
export function sortSandwichFunctions(functions, column, ascending) {
    functions.sort((a, b) => {
        let order;
        if (column === 'name') {
            order = a.name.localeCompare(b.name);
        } else if (column === 'self') {
            order = a.self - b.self;
        } else {
            order = a.total - b.total;
        }
        return ascending ? order : -order;
    });
    return functions;
}

// resourceFilterParams returns the resourceType query values of filters,
// a list of {key, value}.
export function resourceFilterParams(filters) {
    return filters.map(f => f.key + ':' + f.value);
}

// offeredResourceFilters returns the filters whose value attributes, a map
// of key to values, still offers. Other filters would hide all profiles.
export function offeredResourceFilters(filters, attributes) {
    return filters.filter(f => (attributes.get(f.key) || []).includes(f.value));
}

// matchesFrameFilter reports whether a frame is highlighted by the frame
// filter. filterText is expected in lower case.
export function matchesFrameFilter(name, filterText) {
    const frameText = (name || '').toString().toLowerCase();
    return frameText !== '' && frameText.includes(filterText);
}

// buildExport returns the document that is saved when a flame graph is
// exported.
export function buildExport(graph, resourceType, virtualFrames, now) {
    return {
        type: graph.type,
        unit: graph.unit || null,
        data: graph.root,
        exportedAt: now.toISOString(),
        resourceType: resourceType || 'all',
        virtualFrames: virtualFrames
    };
}

// exportFilename returns the name of the file a flame graph of type is exported to.
export function exportFilename(type, now) {
    return `flamegraph-${type}-${now.getTime()}.json`;
}

// The keys are the kinds in the names of the gpu_<kind>_* profiles. The
// order is the order of the legend.
const gpuKinds = new Map([
    ['kernel',   { label: 'kernel',         color: '#257de0' }],
    ['mem',      { label: 'copy / fill',    color: '#f47230' }],
    ['sync',     { label: 'sync wait',      color: '#00b894' }],
    ['uvm',      { label: 'unified memory', color: '#f2a600' }],
    ['jit',      { label: 'JIT',            color: '#ee7fac' }],
    ['overhead', { label: 'overhead',       color: '#008a17' }],
    ['alloc',    { label: 'allocation',     color: '#6a4ce2' }],
]);

// The sum of copied bytes and allocated bytes has no meaning. Thus each
// measure of bytes has its kinds.
const gpuMeasures = new Map([
    ['time',      { label: 'GPU time',   noun: 'GPU time',         field: 'time' }],
    ['moved',     { label: 'Data moved', noun: 'data moved',       field: 'bytes', kinds: ['mem', 'uvm'] }],
    ['allocated', { label: 'Allocated',  noun: 'allocated memory', field: 'bytes', kinds: ['alloc'] }],
]);

function gpuMeasure(measure) {
    return gpuMeasures.get(measure) || gpuMeasures.get('time');
}

export function gpuMeasureLabel(measure) {
    return gpuMeasure(measure).label;
}

// For text such as "12% of the data moved".
export function gpuMeasureNoun(measure) {
    return gpuMeasure(measure).noun;
}

export function gpuMeasureValue(work, measure) {
    const m = gpuMeasure(measure);
    if (m.kinds && !m.kinds.includes(work.kind)) return 0;
    return work[m.field] || 0;
}

export function gpuMeasureTotal(root, measure) {
    let total = 0;
    const visit = node => {
        if (node.work) total += gpuMeasureValue(node.work, measure);
        (node.children || []).forEach(visit);
    };
    if (root) visit(root);
    return total;
}

export function gpuKindLabel(kind) {
    const known = gpuKinds.get(kind);
    return known ? known.label : String(kind);
}

// All unknown kinds have the same neutral color.
export function gpuKindColor(kind) {
    const known = gpuKinds.get(kind);
    return known ? known.color : '#8a8f98';
}

export function sortGPUKinds(kinds) {
    const order = [...gpuKinds.keys()];
    const rank = kind => {
        const i = order.indexOf(kind);
        return i < 0 ? order.length : i;
    };
    return [...new Set(kinds)].sort((a, b) => rank(a) - rank(b) || String(a).localeCompare(String(b)));
}

// A range is a name that the application gave to a period of its work.
export function isGPURange(node) {
    return node.frametype === 'cuda' && !node.work && (node.name || '').startsWith('range:');
}

// Only GPU work has a strong color. Thus the frames of the call stay in the
// background.
export function gpuFrameColor(node) {
    if (node.work) return gpuKindColor(node.work.kind);
    if (isGPURange(node)) return '#eef0f4';
    if (node.frametype === 'native') return '#e2e2e2';
    return '#d5deed';
}

function unitValue(value, decimals) {
    if (value >= 99.95) return Math.round(value).toString();
    if (decimals > 1 && value < 9.995) return value.toFixed(decimals);
    return value.toFixed(1);
}

// steps: [size, unit], largest first.
function scaled(value, steps, decimals) {
    for (const [size, unit] of steps) {
        // 0.9995: a value that rounds to 1000 uses the next unit.
        if (value >= size * 0.9995) return unitValue(value / size, decimals) + ' ' + unit;
    }
    return null;
}

export function formatDuration(ns) {
    if (!(ns > 0)) return '0 ns';
    if (ns >= 36000e9) return unitValue(ns / 3600e9, 1) + ' h';
    if (ns >= 600e9) return unitValue(ns / 60e9, 1) + ' min';
    return scaled(ns, [[1e9, 's'], [1e6, 'ms'], [1e3, 'µs']], 1) || Math.round(ns) + ' ns';
}

export function formatCount(n) {
    if (!(n > 0)) return '0';
    return scaled(n, [[1e9, 'B'], [1e6, 'M'], [1e3, 'K']], 2) || Math.round(n).toString();
}

export function formatBytes(n) {
    if (!(n > 0)) return '0 B';
    return scaled(n, [[1e12, 'TB'], [1e9, 'GB'], [1e6, 'MB'], [1e3, 'kB']], 1) || Math.round(n) + ' B';
}

export function formatGPUShape(dimensions) {
    return String(dimensions || '').replaceAll('x', '×');
}

// route: the types of memory that copy operations read from and wrote to.
export function formatGPURoute(route) {
    return (route.src || '?') + ' → ' + (route.dst || '?');
}

export function formatGPUValue(value, measure) {
    return gpuMeasure(measure).field === 'bytes' ? formatBytes(value) : formatDuration(value);
}

export function gpuWorkKey(node, groupBy) {
    return groupBy === 'base' && node.work.base ? node.work.base : node.name;
}

// One row for each GPU work that has a value in the measure, with the totals
// of all its stacks.
export function gpuWorkRows(root, groupBy, measure) {
    const rows = new Map();
    const visit = node => {
        const value = node.work ? gpuMeasureValue(node.work, measure) : 0;
        if (value > 0) {
            const key = gpuWorkKey(node, groupBy);
            let row = rows.get(key);
            if (!row) {
                row = { key, kind: node.work.kind, value: 0, time: 0, calls: 0, bytes: 0, variants: new Map(), shapes: new Map(), otherShapes: 0, routes: new Map(), otherRoutes: 0 };
                rows.set(key, row);
            }
            row.value += value;
            row.time += node.work.time || 0;
            row.calls += node.work.calls || 0;
            row.bytes += node.work.bytes || 0;
            let variant = row.variants.get(node.name);
            if (!variant) {
                variant = { name: node.name, value: 0, calls: 0 };
                row.variants.set(node.name, variant);
            }
            variant.value += value;
            variant.calls += node.work.calls || 0;
            // A sum counts the shapes that the frames share more than one time.
            row.otherShapes = Math.max(row.otherShapes, node.work.otherShapes || 0);
            for (const s of node.work.shapes || []) {
                const shapeKey = s.grid + ' ' + s.block;
                const shape = row.shapes.get(shapeKey);
                if (shape) {
                    shape.time += s.time;
                    shape.calls += s.calls || 0;
                } else {
                    row.shapes.set(shapeKey, { grid: s.grid, block: s.block, time: s.time, calls: s.calls || 0 });
                }
            }
            row.otherRoutes = Math.max(row.otherRoutes, node.work.otherRoutes || 0);
            for (const r of node.work.routes || []) {
                const routeKey = r.src + ' ' + r.dst;
                const route = row.routes.get(routeKey);
                if (route) {
                    route.bytes += r.bytes;
                    route.time += r.time;
                    route.calls += r.calls || 0;
                } else {
                    row.routes.set(routeKey, { src: r.src, dst: r.dst, bytes: r.bytes, time: r.time, calls: r.calls || 0 });
                }
            }
        }
        (node.children || []).forEach(visit);
    };
    if (root) visit(root);

    return [...rows.values()].map(row => ({
        key: row.key,
        // The instances of a template are different only in their arguments.
        name: row.variants.has(row.key) && row.variants.size === 1 ? row.key : row.key + '<…>',
        kind: row.kind,
        value: row.value,
        time: row.time,
        calls: row.calls,
        bytes: row.bytes,
        variants: [...row.variants.values()].sort((a, b) => b.value - a.value || a.name.localeCompare(b.name)),
        shapes: [...row.shapes.values()].filter(s => s.time > 0).sort((a, b) => b.time - a.time),
        otherShapes: row.otherShapes,
        routes: [...row.routes.values()].filter(r => r.bytes > 0).sort((a, b) => b.bytes - a.bytes),
        otherRoutes: row.otherRoutes,
    }));
}

// The value of one call in the measure of the row. null: the calls are not
// known.
export function gpuRowMean(row) {
    return row.calls > 0 ? row.value / row.calls : null;
}

// Bytes for each second. null: the row does not have bytes and GPU time.
export function gpuRowRate(row) {
    return row.bytes > 0 && row.time > 0 ? row.bytes / (row.time / 1e9) : null;
}

export function gpuRowDetail(row, measure) {
    const parts = [];
    if (row.variants.length > 1) parts.push(row.variants.length + ' variants');
    if (gpuMeasure(measure).field === 'time') {
        if (row.shapes.length > 0) {
            const more = row.shapes.length - 1 + row.otherShapes;
            const shape = row.shapes[0];
            parts.push(formatGPUShape(shape.grid) + ' · ' + formatGPUShape(shape.block) + (more > 0 ? ' +' + more + ' more' : ''));
        }
        if (row.bytes > 0) {
            const rate = gpuRowRate(row);
            parts.push(formatBytes(row.bytes) + (rate === null ? '' : ' at ' + formatBytes(rate) + '/s'));
        }
    } else if (measure === 'moved') {
        if (row.routes.length > 0) {
            const more = row.routes.length - 1 + row.otherRoutes;
            parts.push(formatGPURoute(row.routes[0]) + (more > 0 ? ' +' + more + ' more' : ''));
        }
        // The table has no columns for the calls of the data moved.
        if (row.calls > 0) parts.push(formatCount(row.calls) + ' calls', 'mean ' + formatBytes(gpuRowMean(row)));
    }
    return parts.join(' · ');
}

// The data that the row shows only as a number: its variants, its launch
// dimensions and its routes. Each block is a table of text. The first
// labels columns identify the entry. count is the number of entries in the
// block, total is the number of entries that the row has.
export function gpuRowBreakdown(row, measure) {
    const blocks = [];
    const share = value => row.value > 0 ? (100 * value / row.value).toFixed(1) + '%' : '';
    const meanHeader = gpuMeasure(measure).field === 'time' ? 'Mean' : 'Mean size';

    // labelColumns and extraColumns are the columns before the value and
    // after the share. entries: {labels, value, calls, cells}, where cells
    // are for extraColumns.
    const block = (title, labelColumns, extraColumns, entries, others) => {
        const hasCalls = entries.some(e => e.calls > 0);
        const line = e => [
            ...e.labels, formatGPUValue(e.value, measure), share(e.value), ...(e.cells || extraColumns.map(() => '')),
            ...(hasCalls ? [e.calls > 0 ? formatCount(e.calls) : '', e.calls > 0 ? formatGPUValue(e.value / e.calls, measure) : ''] : []),
        ];
        const lines = entries.map(line);
        // The server limits the entries of each frame. "other" is the remainder.
        const rest = row.value - entries.reduce((sum, e) => sum + e.value, 0);
        if (rest > 0) {
            lines.push(line({
                labels: labelColumns.map((_, i) => i === 0 ? 'other' : ''),
                value: rest,
                calls: Math.max(0, row.calls - entries.reduce((sum, e) => sum + e.calls, 0)),
            }));
        }
        blocks.push({
            title,
            count: entries.length,
            total: entries.length + others,
            labels: labelColumns.length,
            columns: [...labelColumns, gpuMeasureLabel(measure), 'Share', ...extraColumns, ...(hasCalls ? ['Calls', meanHeader] : [])],
            lines,
        });
    };

    if (row.variants.length > 1) {
        block('Variants', ['Name'], [],
            row.variants.map(v => ({ labels: [v.name], value: v.value, calls: v.calls })), 0);
    }
    if (gpuMeasure(measure).field === 'time' && row.shapes.length > 0) {
        block('Grid · block', ['Grid', 'Block'], [],
            row.shapes.map(s => ({ labels: [formatGPUShape(s.grid), formatGPUShape(s.block)], value: s.time, calls: s.calls })),
            row.otherShapes);
    }
    if (measure === 'moved' && row.routes.length > 0) {
        block('Source → destination', ['Source → destination'], ['GPU time', 'Rate'],
            row.routes.map(r => {
                const rate = gpuRowRate(r);
                return {
                    labels: [formatGPURoute(r)], value: r.bytes, calls: r.calls,
                    cells: [r.time > 0 ? formatDuration(r.time) : '', rate === null ? '' : formatBytes(rate) + '/s'],
                };
            }),
            row.otherRoutes);
    }
    return blocks;
}

// One line for each route of the row, with its bytes and its rate.
export function gpuRouteLines(row) {
    const lines = row.routes.map(route => {
        const rate = gpuRowRate(route);
        return formatGPURoute(route) + ': ' + formatBytes(route.bytes) + (rate === null ? '' : ' at ' + formatBytes(rate) + '/s');
    });
    if (row.otherRoutes > 0) lines.push('+' + row.otherRoutes + ' more');
    return lines;
}

// Rows without a mean or a rate go last in the two directions.
export function sortGPURows(rows, column, ascending) {
    const dir = ascending ? 1 : -1;
    rows.sort((a, b) => {
        let order = 0;
        if (column === 'name') {
            order = dir * a.name.localeCompare(b.name);
        } else if (column === 'calls') {
            order = dir * (a.calls - b.calls);
        } else if (column === 'time') {
            order = dir * (a.time - b.time);
        } else if (column === 'mean' || column === 'rate') {
            const get = column === 'mean' ? gpuRowMean : gpuRowRate;
            const ma = get(a), mb = get(b);
            if (ma === null || mb === null) {
                order = (ma === null) - (mb === null);
            } else {
                order = dir * (ma - mb);
            }
        } else {
            order = dir * (a.value - b.value);
        }
        return order || b.value - a.value || a.name.localeCompare(b.name);
    });
    return rows;
}

function gpuFrameCopy(node) {
    const copy = { name: node.name, value: 0, children: [] };
    if (node.filename) copy.filename = node.filename;
    if (node.frametype) copy.frametype = node.frametype;
    return copy;
}

// The result is a copy with only the stacks of the work that keep accepts
// and that has a value in the measure. The width of a frame is that value.
// The result is null if there is no such work.
export function gpuPrune(node, keep, measure) {
    const copy = gpuFrameCopy(node);
    const value = node.work && keep(node) ? gpuMeasureValue(node.work, measure) : 0;
    if (value > 0) {
        copy.work = node.work;
        copy.value = value;
    }
    for (const child of node.children || []) {
        const kept = gpuPrune(child, keep, measure);
        if (kept) {
            copy.children.push(kept);
            copy.value += kept.value;
        }
    }
    return copy.value > 0 ? copy : null;
}

// a can be unset.
function mergeGPUWork(a, b) {
    if (!a) return { ...b, shapes: [...(b.shapes || [])], routes: [...(b.routes || [])] };
    a.time += b.time || 0;
    a.bytes = (a.bytes || 0) + (b.bytes || 0);
    a.calls = (a.calls || 0) + (b.calls || 0);
    a.shapes.push(...(b.shapes || []));
    a.otherShapes = Math.max(a.otherShapes || 0, b.otherShapes || 0);
    a.routes.push(...(b.routes || []));
    a.otherRoutes = Math.max(a.otherRoutes || 0, b.otherRoutes || 0);
    return a;
}

// The result is a copy without the frames that drop accepts. Their children
// go to the next frame that stays. GPU work always stays, because the view
// is about it.
export function gpuDropFrames(root, drop) {
    const childrenByName = new WeakMap();
    const childOf = (parent, node) => {
        let byName = childrenByName.get(parent);
        if (!byName) {
            byName = new Map();
            childrenByName.set(parent, byName);
        }
        let child = byName.get(node.name);
        if (!child) {
            child = gpuFrameCopy(node);
            byName.set(node.name, child);
            parent.children.push(child);
        }
        return child;
    };
    const walk = (node, target) => {
        for (const child of node.children || []) {
            if (!child.work && drop(child)) {
                walk(child, target);
                continue;
            }
            const copy = childOf(target, child);
            copy.value += child.value;
            if (child.work) copy.work = mergeGPUWork(copy.work, child.work);
            walk(child, copy);
        }
    };

    const out = gpuFrameCopy(root);
    out.value = root.value;
    walk(root, out);
    return out;
}

// path: the names of the frames below root. null: there is no such path.
export function gpuPathNodes(root, path) {
    const nodes = [];
    let node = root;
    for (const name of path) {
        node = (node.children || []).find(c => c.name === name);
        if (!node) return null;
        nodes.push(node);
    }
    return nodes;
}

// The tree with only the stacks through the frame at path. null: there is no
// such frame.
export function gpuSubtree(root, path) {
    const nodes = gpuPathNodes(root, path);
    if (!nodes) return null;
    if (nodes.length === 0) return root;

    let tree = nodes[nodes.length - 1];
    const value = tree.value;
    for (const node of [root, ...nodes.slice(0, -1)].reverse()) {
        const parent = gpuFrameCopy(node);
        parent.value = value;
        parent.children.push(tree);
        tree = parent;
    }
    return tree;
}

// The frames that have work that matches accepts on their stacks.
export function gpuHits(root, matches) {
    const hits = new Set();
    const visit = node => {
        let hit = Boolean(node.work) && matches(node);
        for (const child of node.children || []) {
            if (visit(child)) hit = true;
        }
        if (hit) hits.add(node);
        return hit;
    };
    if (root) visit(root);
    return hits;
}

// x0 and x1 are fractions of the width. Frames narrower than minWidth, and
// the frames above them, are not in the result.
export function gpuLayout(root, minWidth) {
    const frames = [];
    if (!root || !(root.value > 0)) return frames;
    const place = (node, parent, depth, x0) => {
        const frame = { node, parent, depth, x0, x1: x0 + node.value / root.value };
        frames.push(frame);
        let x = x0;
        for (const child of [...(node.children || [])].sort((a, b) => b.value - a.value)) {
            const width = child.value / root.value;
            if (width >= (minWidth || 0)) place(child, frame, depth + 1, x);
            x += width;
        }
    };
    place(root, null, 0, 0);
    return frames;
}

export function gpuDepth(root) {
    return 1 + (root.children || []).reduce((max, child) => Math.max(max, gpuDepth(child)), 0);
}

// The root is not in the path.
export function gpuFramePath(frame) {
    const path = [];
    for (let f = frame; f && f.parent; f = f.parent) path.unshift(f.node.name);
    return path;
}

// native: the number of different native frames. other: the calls have
// frames of a different type. ranges: there are ranges. templates: work has
// a base name.
export function gpuFrameStats(root) {
    const native = new Set();
    let other = false, ranges = false, templates = false;
    const visit = node => {
        if (isGPURange(node)) {
            ranges = true;
        } else if (node.work) {
            templates = templates || Boolean(node.work.base);
        } else {
            if (node.frametype === 'native') {
                native.add(node.name);
            } else {
                other = true;
            }
        }
        (node.children || []).forEach(visit);
    };
    ((root && root.children) || []).forEach(visit);
    return { native: native.size, other, ranges, templates };
}

// total: the value that is 100%.
export function gpuFrameLabel(node, total, measure) {
    const share = total > 0 ? (100 * node.value / total).toFixed(1) + '%, ' : '';
    const base = node.name + ' (' + share + formatGPUValue(node.value, measure) + ')';
    if (node.work) return base + ' — ' + gpuKindLabel(node.work.kind);
    return node.filename ? base + ' — ' + node.filename : base;
}
