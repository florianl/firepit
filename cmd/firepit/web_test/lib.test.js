// Unit tests of the helpers of the web UI. Run with: make test-web

import assert from 'node:assert/strict';
import { test } from 'node:test';

import {
    buildExport,
    exportFilename,
    formatBytes,
    formatCount,
    formatDuration,
    formatGPURoute,
    formatGPUShape,
    formatGPUValue,
    formatTime,
    frameColor,
    frameLabel,
    frameTypeColor,
    gpuDepth,
    gpuDropFrames,
    gpuFrameColor,
    gpuFrameLabel,
    gpuFramePath,
    gpuFrameStats,
    gpuHits,
    gpuKindColor,
    gpuKindLabel,
    gpuLayout,
    gpuMeasureLabel,
    gpuMeasureNoun,
    gpuMeasureTotal,
    gpuMeasureValue,
    gpuPathNodes,
    gpuPrune,
    gpuRouteLines,
    gpuRowBreakdown,
    gpuRowDetail,
    gpuRowMean,
    gpuRowRate,
    gpuSubtree,
    gpuWorkKey,
    gpuWorkRows,
    hasData,
    hasHeatMapData,
    hasSandwichData,
    hasSpectrogramData,
    heatMapCells,
    matchesFrameFilter,
    nameSaturation,
    offeredResourceFilters,
    resourceFilterParams,
    sanitizeId,
    sortGPUKinds,
    sortGPURows,
    sortSandwichFunctions,
    spectrogramLayout,
    toQuery,
    wrapText,
} from '../web/lib.js';

test('frameTypeColor maps frame types to colors within the RGB range', () => {
    assert.equal(frameTypeColor('go', 0), 'rgb(0,173,196)');
    assert.equal(frameTypeColor('ruby', 1), 'rgb(255,155,0)');
    assert.equal(frameTypeColor('unknown', 0.5), null);
    const types = ['kernel', 'native', 'cpython', 'jvm', 'dotnet', 'v8js', 'ruby', 'perl', 'php', 'beam', 'go', 'rust', 'luajit', 'cuda', 'virtual'];
    for (const type of types) {
        for (const saturation of [0, 0.25, 0.5, 1]) {
            const color = frameTypeColor(type, saturation);
            const m = /^rgb\((\d+),(\d+),(\d+)\)$/.exec(color);
            assert.ok(m, `${type}: ${color}`);
            for (const channel of m.slice(1)) {
                assert.ok(Number(channel) <= 255, `${type} at ${saturation}: ${color}`);
            }
        }
    }
});

test('nameSaturation is between 0 and 1', () => {
    assert.equal(nameSaturation(undefined), 0);
    assert.equal(nameSaturation('(anonymous)'), 0);
    for (const name of ['main', 'java.lang.Thread.run()', 'z'.repeat(40), '☃']) {
        const s = nameSaturation(name);
        assert.ok(s >= 0 && s <= 1, `${name}: ${s}`);
    }
    // Only the symbol before the arguments and its first characters count.
    assert.equal(nameSaturation('foo(int)'), nameSaturation('foo(char*)'));
    assert.equal(nameSaturation('abcdefgXXX'), nameSaturation('abcdefgYYY'));
    assert.notEqual(nameSaturation('aaaa'), nameSaturation('bbbb'));
});

test('frameColor needs a known frame type', () => {
    assert.equal(frameColor('', 'main'), null);
    assert.equal(frameColor(undefined, 'main'), null);
    assert.equal(frameColor('cobol', 'main'), null);
    assert.equal(frameColor('go', 'main'), 'rgb(36,205,225)');
    assert.match(frameColor('native', undefined), /^rgb\(/);
});

test('frameLabel describes a frame', () => {
    assert.equal(frameLabel('main', 0.5, 42), 'main (50.000%, 42 samples)');
    assert.equal(frameLabel('main', 1, 7, 'main.go:12'), 'main (100.000%, 7 samples) — main.go:12');
    assert.equal(frameLabel('f', 1 / 3, 1, ''), 'f (33.333%, 1 samples)');
    assert.equal(frameLabel('', 0, 0), ' (0.000%, 0 samples)');
});

test('toQuery prefixes non-empty queries', () => {
    assert.equal(toQuery(new URLSearchParams()), '');
    assert.equal(toQuery(new URLSearchParams({ a: '1' })), '?a=1');
    assert.equal(toQuery(new URLSearchParams({ resourceType: 'service.name:a b', virtualFrames: '' })),
        '?resourceType=service.name%3Aa+b&virtualFrames=');
});

test('sanitizeId replaces characters not valid in an id', () => {
    assert.equal(sanitizeId('samples(count)'), 'samples_count_');
    assert.equal(sanitizeId('cpu'), 'cpu');
    assert.equal(sanitizeId('alloc "space" <bytes>'), 'alloc__space___bytes_');
    assert.equal(sanitizeId(42), '42');
});

test('hasData requires children', () => {
    assert.equal(hasData(null), false);
    assert.equal(hasData(undefined), false);
    assert.equal(hasData({ name: 'root', value: 0 }), false);
    assert.equal(hasData({ name: 'root', children: [] }), false);
    assert.equal(hasData({ name: 'root', children: [{ name: 'main', value: 1 }] }), true);
});

test('hasHeatMapData requires seconds', () => {
    assert.equal(hasHeatMapData(null), false);
    assert.equal(hasHeatMapData({ numSeconds: 0 }), false);
    assert.equal(hasHeatMapData({ numSeconds: 3 }), true);
});

test('hasSpectrogramData requires buckets', () => {
    assert.equal(hasSpectrogramData(null), false);
    assert.equal(hasSpectrogramData({ numBuckets: 0 }), false);
    assert.equal(hasSpectrogramData({ numBuckets: 2 }), true);
});

test('spectrogramLayout skips the rows of collapsed categories', () => {
    const a1 = { value: '1' }, a2 = { value: '2' }, b1 = { value: 'x' };
    const categories = [
        { key: 'a', rows: [a1, a2] },
        { key: 'b', rows: [b1] },
    ];
    assert.deepEqual(spectrogramLayout(categories, new Set(), 20, 10, 5), {
        headers: [
            { key: 'a', count: 2, collapsed: false, y: 0 },
            { key: 'b', count: 1, collapsed: false, y: 45 },
        ],
        rows: [
            { key: 'a', row: a1, y: 20 },
            { key: 'a', row: a2, y: 30 },
            { key: 'b', row: b1, y: 65 },
        ],
        height: 80,
    });
    assert.deepEqual(spectrogramLayout(categories, new Set(['a']), 20, 10, 5), {
        headers: [
            { key: 'a', count: 2, collapsed: true, y: 0 },
            { key: 'b', count: 1, collapsed: false, y: 25 },
        ],
        rows: [{ key: 'b', row: b1, y: 45 }],
        height: 60,
    });
});

test('hasSandwichData requires functions', () => {
    assert.equal(hasSandwichData(null), false);
    assert.equal(hasSandwichData({ root: null }), false);
    assert.equal(hasSandwichData({ functions: [] }), false);
    assert.equal(hasSandwichData({ functions: [{ name: 'main', self: 1, total: 1 }] }), true);
});

test('heatMapCells flattens the non-zero cells', () => {
    assert.deepEqual(heatMapCells({ numSeconds: 0, numSubBuckets: 2, cells: [] }), []);
    assert.deepEqual(heatMapCells({ numSeconds: 2, numSubBuckets: 3, cells: [0, 4, 0, 1, 0, 2] }), [
        { xi: 0, yi: 1, v: 4 },
        { xi: 1, yi: 0, v: 1 },
        { xi: 1, yi: 2, v: 2 },
    ]);
});

test('wrapText breaks at separators', () => {
    assert.deepEqual(wrapText('main', 10), ['main']);
    assert.deepEqual(wrapText('', 10), ['']);
    assert.deepEqual(wrapText('runtime.mallocgc', 12), ['runtime.', 'mallocgc']);
    assert.deepEqual(wrapText('a_b-c.d', 3), ['a_b', '-c.', 'd']);
    assert.deepEqual(wrapText('averylongword.x', 5), ['averylongword', '.x']);
});

test('offeredResourceFilters drops filters no longer offered', () => {
    const attrs = new Map([['service.name', ['api', 'db']], ['host', []]]);
    const filters = [
        { key: 'service.name', value: 'api' },
        { key: 'service.name', value: 'gone' },
        { key: 'host', value: 'a' },
        { key: 'missing', value: 'x' },
    ];
    assert.deepEqual(offeredResourceFilters(filters, attrs), [{ key: 'service.name', value: 'api' }]);
});

test('formatTime rounds to integers', () => {
    assert.equal(formatTime(12), '12');
    assert.equal(formatTime(12.5), '13');
    assert.equal(formatTime(0.2), '0');
});

test('sortSandwichFunctions sorts by column and direction', () => {
    const functions = () => [
        { name: 'b', self: 1, total: 30 },
        { name: 'c', self: 5, total: 10 },
        { name: 'a', self: 3, total: 20 },
    ];
    const names = (column, ascending) => sortSandwichFunctions(functions(), column, ascending).map(f => f.name).join('');
    assert.equal(names('total', false), 'bac');
    assert.equal(names('total', true), 'cab');
    assert.equal(names('self', false), 'cab');
    assert.equal(names('self', true), 'bac');
    assert.equal(names('name', true), 'abc');
    assert.equal(names('name', false), 'cba');

    // Sorts in place.
    const list = functions();
    assert.equal(sortSandwichFunctions(list, 'name', true), list);
    assert.equal(list[0].name, 'a');
});

test('resourceFilterParams joins keys and values', () => {
    assert.deepEqual(resourceFilterParams([]), []);
    assert.deepEqual(
        resourceFilterParams([{ key: 'service.name', value: 'api' }, { key: 'url', value: 'http://x' }]),
        ['service.name:api', 'url:http://x']);
});

test('matchesFrameFilter compares case-insensitively', () => {
    assert.equal(matchesFrameFilter('runtime.mallocGC', 'mallocgc'), true);
    assert.equal(matchesFrameFilter('runtime.mallocGC', 'free'), false);
    assert.equal(matchesFrameFilter('', 'x'), false);
    assert.equal(matchesFrameFilter(undefined, 'x'), false);
    assert.equal(matchesFrameFilter(12345, '234'), true);
});

test('buildExport describes the exported graph', () => {
    const now = new Date(Date.UTC(2026, 0, 2, 3, 4, 5));
    const root = { name: 'root', value: 1 };
    assert.deepEqual(buildExport({ type: 'cpu', unit: 'ns', root }, 'service.name:api', ['thread.name'], now), {
        type: 'cpu',
        unit: 'ns',
        data: root,
        exportedAt: '2026-01-02T03:04:05.000Z',
        resourceType: 'service.name:api',
        virtualFrames: ['thread.name'],
    });
    const plain = buildExport({ type: 'cpu', root }, '', [], now);
    assert.equal(plain.unit, null);
    assert.equal(plain.resourceType, 'all');
});

test('exportFilename names the type and time', () => {
    const now = new Date(Date.UTC(2026, 0, 2, 3, 4, 5));
    assert.equal(exportFilename('samples(count)', now), 'flamegraph-samples(count)-1767323045000.json');
});

test('formatDuration selects the unit', () => {
    assert.equal(formatDuration(0), '0 ns');
    assert.equal(formatDuration(850), '850 ns');
    assert.equal(formatDuration(5300), '5.3 µs');
    assert.equal(formatDuration(119e3), '119 µs');
    assert.equal(formatDuration(3.2e6), '3.2 ms');
    assert.equal(formatDuration(49e9), '49.0 s');
    assert.equal(formatDuration(256.6e9), '257 s');
    assert.equal(formatDuration(1500e9), '25.0 min');
    assert.equal(formatDuration(72000e9), '20.0 h');
    // No "1000 µs".
    assert.equal(formatDuration(999.96e3), '1.0 ms');
});

test('formatCount and formatBytes select the unit', () => {
    assert.equal(formatCount(0), '0');
    assert.equal(formatCount(980), '980');
    assert.equal(formatCount(12.4e3), '12.4 K');
    assert.equal(formatCount(412e3), '412 K');
    assert.equal(formatCount(5.036e6), '5.04 M');
    assert.equal(formatCount(2e9), '2.00 B');
    assert.equal(formatBytes(512), '512 B');
    assert.equal(formatBytes(392e3), '392 kB');
    assert.equal(formatBytes(38.6e9), '38.6 GB');
    assert.equal(formatGPUShape('64x1x1'), '64×1×1');
    assert.equal(formatGPUShape(undefined), '');
});

test('GPU kinds have a label, a color and an order', () => {
    assert.equal(gpuKindLabel('mem'), 'copy / fill');
    assert.equal(gpuKindLabel('new'), 'new');
    assert.notEqual(gpuKindColor('kernel'), gpuKindColor('mem'));
    assert.equal(gpuKindColor('new'), gpuKindColor('other'));
    assert.deepEqual(sortGPUKinds(['zz', 'sync', 'kernel', 'sync', 'aa']), ['kernel', 'sync', 'aa', 'zz']);
});

// The GPU time is in the work, for example {kind: 'kernel', time: 30}.
function frame(name, frametype, children, work) {
    const node = { name, frametype, children: children || [] };
    if (work) node.work = work;
    node.value = node.children.reduce((sum, c) => sum + c.value, work ? work.time : 0);
    return node;
}

// Two instances of the template k, a copy and a kernel without a Python call.
function gpuTree() {
    const shape = (grid, time) => ({ grid, block: '64x1x1', time });
    return frame('root', undefined, [
        frame('train', 'cpython', [
            frame('forward', 'cpython', [
                frame('[0x1]', 'native', [
                    frame('range:aten::relu', 'cuda', [
                        frame('k<a>', 'cuda', [], { kind: 'kernel', base: 'k', time: 30, calls: 10, shapes: [shape('4x1x1', 20), shape('8x1x1', 10)] }),
                    ]),
                ]),
                frame('[0x2]', 'native', [
                    frame('range:aten::relu', 'cuda', [
                        frame('k<a>', 'cuda', [], { kind: 'kernel', base: 'k', time: 10, calls: 10, shapes: [shape('8x1x1', 10)] }),
                        frame('k<b>', 'cuda', [], { kind: 'kernel', base: 'k', time: 20, shapes: [shape('8x1x1', 20)], otherShapes: 3 }),
                    ]),
                ]),
            ]),
            frame('to_device', 'cpython', [
                frame('memcpy:HtoD', 'cuda', [], { kind: 'mem', time: 40, bytes: 80 }),
            ]),
        ]),
        frame('thread_main', 'native', [
            frame('sgemm', 'cuda', [], { kind: 'kernel', time: 5 }),
        ]),
    ]);
}

const names = node => node.children.map(c => c.name);

test('gpuWorkRows adds up the work of all stacks', () => {
    const rows = sortGPURows(gpuWorkRows(gpuTree(), 'base'), 'value', false);
    assert.deepEqual(rows.map(r => [r.key, r.name, r.kind, r.value, r.calls, r.bytes, r.variants.length]), [
        ['k', 'k<…>', 'kernel', 60, 20, 0, 2],
        ['memcpy:HtoD', 'memcpy:HtoD', 'mem', 40, 0, 80, 1],
        ['sgemm', 'sgemm', 'kernel', 5, 0, 0, 1],
    ]);
    assert.deepEqual(rows[0].shapes, [
        { grid: '8x1x1', block: '64x1x1', time: 40, calls: 0 },
        { grid: '4x1x1', block: '64x1x1', time: 20, calls: 0 },
    ]);
    assert.equal(rows[0].otherShapes, 3);

    const full = gpuWorkRows(gpuTree(), 'name');
    assert.deepEqual(full.map(r => [r.name, r.value]).sort(), [['k<a>', 40], ['k<b>', 20], ['memcpy:HtoD', 40], ['sgemm', 5]]);
    assert.deepEqual(gpuWorkRows(null, 'base'), []);
});

test('gpuRowDetail and gpuRowMean describe a row', () => {
    const rows = sortGPURows(gpuWorkRows(gpuTree(), 'base'), 'value', false);
    assert.equal(gpuRowDetail(rows[0]), '2 variants · 8×1×1 · 64×1×1 +4 more');
    assert.equal(gpuRowDetail(rows[1]), '80 B at 2.0 GB/s');
    assert.equal(gpuRowDetail(rows[2]), '');
    assert.equal(gpuRowMean(rows[0]), 3);
    assert.equal(gpuRowMean(rows[1]), null);
});

test('sortGPURows keeps rows without a mean last', () => {
    const rows = gpuWorkRows(gpuTree(), 'name');
    assert.deepEqual(sortGPURows(rows, 'mean', true).map(r => r.name), ['k<a>', 'memcpy:HtoD', 'k<b>', 'sgemm']);
    assert.deepEqual(sortGPURows(rows, 'mean', false).map(r => r.name), ['k<a>', 'memcpy:HtoD', 'k<b>', 'sgemm']);
    assert.deepEqual(sortGPURows(rows, 'name', true).map(r => r.name), ['k<a>', 'k<b>', 'memcpy:HtoD', 'sgemm']);
    assert.deepEqual(sortGPURows(rows, 'calls', false).map(r => r.name)[0], 'k<a>');
    assert.deepEqual(sortGPURows(rows, 'value', true).map(r => r.name)[0], 'sgemm');
});

test('gpuPrune keeps the stacks of the accepted work', () => {
    const tree = gpuTree();
    const pruned = gpuPrune(tree, node => gpuWorkKey(node, 'name') === 'k<a>');
    assert.equal(pruned.value, 40);
    assert.deepEqual(names(pruned), ['train']);
    assert.deepEqual(names(pruned.children[0]), ['forward']);
    assert.deepEqual(pruned.children[0].children[0].children.map(c => [c.name, c.value]), [['[0x1]', 30], ['[0x2]', 10]]);
    assert.equal(gpuPrune(tree, () => false), null);
    // A copy: the flame graph changes its data.
    const all = gpuPrune(tree, () => true);
    assert.equal(all.value, tree.value);
    assert.notEqual(all.children[0], tree.children[0]);
    assert.equal(tree.children[0].value, 100);
});

test('gpuDropFrames merges the children of the dropped frames', () => {
    const tree = gpuTree();
    const dropped = gpuDropFrames(tree, node => node.frametype === 'native');
    assert.equal(dropped.value, 105);
    assert.deepEqual(names(dropped), ['train', 'sgemm']);
    const forward = dropped.children[0].children[0];
    assert.deepEqual(names(forward), ['range:aten::relu']);
    assert.deepEqual(forward.children[0].children.map(c => [c.name, c.value, c.work.time, c.work.calls || 0]), [['k<a>', 40, 40, 20], ['k<b>', 20, 20, 0]]);
    // The source is not changed.
    assert.equal(tree.children[0].children[0].children[0].children[0].children[0].work.time, 30);
    assert.deepEqual(sortGPURows(gpuWorkRows(dropped, 'base'), 'value', false).map(r => [r.key, r.value]),
        [['k', 60], ['memcpy:HtoD', 40], ['sgemm', 5]]);
});

test('gpuSubtree limits the tree to one frame', () => {
    const tree = gpuTree();
    assert.equal(gpuPathNodes(tree, ['train', 'nothing']), null);
    assert.deepEqual(gpuPathNodes(tree, ['train', 'forward']).map(n => n.name), ['train', 'forward']);
    assert.equal(gpuSubtree(tree, ['nothing']), null);
    assert.equal(gpuSubtree(tree, []), tree);

    const sub = gpuSubtree(tree, ['train', 'forward']);
    assert.deepEqual([sub.name, sub.value, names(sub)], ['root', 60, ['train']]);
    assert.deepEqual([sub.children[0].value, names(sub.children[0])], [60, ['forward']]);
    assert.deepEqual(gpuWorkRows(sub, 'base').map(r => [r.key, r.value]), [['k', 60]]);
});

test('gpuHits and gpuLayout place and mark the frames', () => {
    const tree = gpuTree();
    const hits = gpuHits(tree, node => node.work.kind === 'mem');
    assert.deepEqual([...hits].map(n => n.name).sort(), ['memcpy:HtoD', 'root', 'to_device', 'train']);
    assert.equal(gpuHits(null, () => true).size, 0);

    const frames = gpuLayout(tree, 0);
    assert.equal(frames.length, 14);
    assert.deepEqual([frames[0].x0, frames[0].x1, frames[0].depth], [0, 1, 0]);
    const train = frames.find(f => f.node.name === 'train');
    assert.deepEqual([train.x0, train.depth], [0, 1]);
    assert.ok(Math.abs(train.x1 - 100 / 105) < 1e-9);
    // The children are in the order of their time.
    const forward = frames.find(f => f.node.name === 'forward');
    const toDevice = frames.find(f => f.node.name === 'to_device');
    assert.ok(Math.abs(toDevice.x0 - forward.x1) < 1e-9);
    assert.deepEqual(gpuFramePath(frames.find(f => f.node.name === 'k<b>')), ['train', 'forward', '[0x2]', 'range:aten::relu', 'k<b>']);
    assert.deepEqual(gpuFramePath(frames[0]), []);

    // sgemm has 5 of 105.
    assert.equal(gpuLayout(tree, 0.06).some(f => f.node.name === 'sgemm' || f.node.name === 'thread_main'), false);
    assert.deepEqual(gpuLayout({ name: 'root', value: 0 }, 0), []);
    assert.equal(gpuDepth(tree), 6);
});

test('gpuFrameStats, gpuFrameColor and gpuFrameLabel describe the frames', () => {
    const tree = gpuTree();
    assert.deepEqual(gpuFrameStats(tree), { native: 3, other: true, ranges: true, templates: true });
    assert.deepEqual(gpuFrameStats(null), { native: 0, other: false, ranges: false, templates: false });
    assert.deepEqual(gpuFrameStats(frame('root', undefined, [tree.children[1]])), { native: 1, other: false, ranges: false, templates: false });

    const kernel = tree.children[1].children[0];
    assert.equal(gpuFrameColor(kernel), gpuKindColor('kernel'));
    const colors = [{ frametype: 'cuda', name: 'range:x' }, { frametype: 'native', name: 'f' }, { frametype: 'cpython', name: 'f' }].map(gpuFrameColor);
    assert.equal(new Set([...colors, gpuKindColor('kernel')]).size, 4);

    assert.equal(gpuFrameLabel(kernel, 50), 'sgemm (10.0%, 5 ns) — kernel');
    assert.equal(gpuFrameLabel({ name: 'f', value: 2e9, filename: 'a.py:3' }, 0), 'f (2.0 s) — a.py:3');
});

// gpuTree with work that has bytes and no GPU time.
function gpuBytesTree() {
    const tree = gpuTree();
    tree.children[0].children.push(
        frame('pin_memory', 'cpython', [
            frame('alloc:pinned', 'cuda', [], { kind: 'alloc', time: 0, bytes: 300, calls: 3 }),
        ]),
    );
    tree.children.push(
        frame('alloc:device', 'cuda', [], { kind: 'alloc', time: 0, bytes: 100 }),
        frame('uvm:HtoD', 'cuda', [], { kind: 'uvm', time: 20, bytes: 20 }),
    );
    tree.value += 20;
    return tree;
}

test('a GPU measure selects the value of the work', () => {
    const copy = { kind: 'mem', time: 40, bytes: 80 };
    const alloc = { kind: 'alloc', time: 0, bytes: 100 };
    assert.equal(gpuMeasureValue(copy, 'time'), 40);
    assert.equal(gpuMeasureValue(copy, 'moved'), 80);
    assert.equal(gpuMeasureValue(copy, 'allocated'), 0);
    assert.equal(gpuMeasureValue(alloc, 'allocated'), 100);
    assert.equal(gpuMeasureValue(alloc, 'moved'), 0);
    assert.equal(gpuMeasureValue(alloc, 'time'), 0);
    assert.equal(gpuMeasureValue({ kind: 'kernel', time: 5 }, 'moved'), 0);
    // An unknown measure is the GPU time.
    assert.equal(gpuMeasureValue(copy, undefined), 40);

    const tree = gpuBytesTree();
    assert.equal(gpuMeasureTotal(tree, 'time'), 125);
    assert.equal(gpuMeasureTotal(tree, 'moved'), 100);
    assert.equal(gpuMeasureTotal(tree, 'allocated'), 400);
    assert.equal(gpuMeasureTotal(gpuTree(), 'allocated'), 0);
    assert.equal(gpuMeasureTotal(null, 'time'), 0);

    assert.equal(gpuMeasureLabel('moved'), 'Data moved');
    assert.equal(gpuMeasureNoun('allocated'), 'allocated memory');
    assert.equal(formatGPUValue(2e9, 'time'), '2.0 s');
    assert.equal(formatGPUValue(2e9, 'moved'), '2.0 GB');
    assert.equal(gpuKindLabel('alloc'), 'allocation');
});

test('gpuPrune and gpuWorkRows use the measure', () => {
    const tree = gpuBytesTree();

    const time = gpuPrune(tree, () => true, 'time');
    assert.deepEqual([time.value, names(time)], [125, ['train', 'thread_main', 'uvm:HtoD']]);
    assert.deepEqual(names(time.children[0]), ['forward', 'to_device']);

    const moved = gpuPrune(tree, () => true, 'moved');
    assert.deepEqual([moved.value, names(moved)], [100, ['train', 'uvm:HtoD']]);
    assert.deepEqual(moved.children[0].children.map(c => [c.name, c.value]), [['to_device', 80]]);
    assert.deepEqual(sortGPURows(gpuWorkRows(moved, 'base', 'moved'), 'value', false).map(r => [r.name, r.kind, r.value, r.time, r.bytes]),
        [['memcpy:HtoD', 'mem', 80, 40, 80], ['uvm:HtoD', 'uvm', 20, 20, 20]]);

    const allocated = gpuPrune(tree, () => true, 'allocated');
    assert.deepEqual([allocated.value, names(allocated)], [400, ['train', 'alloc:device']]);
    const rows = sortGPURows(gpuWorkRows(allocated, 'base', 'allocated'), 'value', false);
    assert.deepEqual(rows.map(r => [r.name, r.kind, r.value, r.time, r.calls]),
        [['alloc:pinned', 'alloc', 300, 0, 3], ['alloc:device', 'alloc', 100, 0, 0]]);
    assert.equal(gpuRowMean(rows[0]), 100);
    assert.equal(gpuRowDetail(rows[0], 'allocated'), '');
    assert.equal(gpuFrameLabel(allocated.children[1], allocated.value, 'allocated'), 'alloc:device (25.0%, 100 B) — allocation');

    // Rows of a tree that has work of other measures.
    assert.deepEqual(gpuWorkRows(tree, 'base', 'allocated').map(r => r.name).sort(), ['alloc:device', 'alloc:pinned']);
    assert.equal(gpuPrune(tree, node => node.name === 'sgemm', 'moved'), null);
    assert.equal(gpuPrune(gpuTree(), () => true, 'allocated'), null);
});

test('gpuRowRate gives the bytes for each second', () => {
    const rows = sortGPURows(gpuWorkRows(gpuBytesTree(), 'base', 'moved'), 'value', false);
    assert.deepEqual(rows.map(r => [r.name, gpuRowRate(r)]), [['memcpy:HtoD', 2e9], ['uvm:HtoD', 1e9]]);
    assert.deepEqual(sortGPURows(rows, 'rate', true).map(r => r.name), ['uvm:HtoD', 'memcpy:HtoD']);
    assert.deepEqual(sortGPURows(rows, 'time', false).map(r => r.name), ['memcpy:HtoD', 'uvm:HtoD']);

    assert.equal(gpuRowDetail(rows[1], 'moved'), '');
    rows[1].calls = 4;
    assert.equal(gpuRowDetail(rows[1], 'moved'), '4 calls · mean 5 B');

    // Rows without a rate go last.
    const time = gpuWorkRows(gpuBytesTree(), 'base', 'time');
    assert.equal(gpuRowRate(time.find(r => r.key === 'k')), null);
    assert.deepEqual(sortGPURows(time, 'rate', true).map(r => r.name), ['uvm:HtoD', 'memcpy:HtoD', 'k<…>', 'sgemm']);
    assert.deepEqual(sortGPURows(time, 'rate', false).map(r => r.name), ['memcpy:HtoD', 'uvm:HtoD', 'k<…>', 'sgemm']);
    assert.equal(gpuRowDetail(time.find(r => r.name === 'uvm:HtoD'), 'time'), '20 B at 1.0 GB/s');
});

test('the rows of the data moved have the routes of the copy operations', () => {
    const route = (src, dst, bytes, time) => ({ src, dst, bytes, time, calls: 0 });
    const copy = (routes, otherRoutes) => {
        const work = { kind: 'mem', time: 0, bytes: 0, routes };
        if (otherRoutes) work.otherRoutes = otherRoutes;
        for (const r of routes) {
            work.time += r.time;
            work.bytes += r.bytes;
        }
        return frame('memcpy:HtoD', 'cuda', [], work);
    };
    const tree = frame('root', undefined, [
        frame('load', 'cpython', [
            frame('[0x1]', 'native', [copy([route('pageable', 'device', 60, 60), route('pinned', 'device', 20, 5)])]),
            // Without bytes: not a route of the data moved.
            frame('[0x2]', 'native', [copy([route('pinned', 'device', 100, 20), route('device', 'device', 0, 7)], 2)]),
        ]),
        frame('memset', 'cuda', [], { kind: 'mem', time: 10, bytes: 10 }),
    ]);

    assert.equal(formatGPURoute({ src: 'pinned', dst: 'device' }), 'pinned → device');
    assert.equal(formatGPURoute({ src: 'pinned', dst: '' }), 'pinned → ?');

    const check = root => {
        const rows = sortGPURows(gpuWorkRows(root, 'base', 'moved'), 'value', false);
        assert.deepEqual(rows.map(r => [r.name, r.value, r.routes, r.otherRoutes]), [
            ['memcpy:HtoD', 180, [route('pinned', 'device', 120, 25), route('pageable', 'device', 60, 60)], 2],
            ['memset', 10, [], 0],
        ]);
        assert.equal(gpuRowDetail(rows[0], 'moved'), 'pinned → device +3 more');
        assert.deepEqual(gpuRouteLines(rows[0]), ['pinned → device: 120 B at 4.8 GB/s', 'pageable → device: 60 B at 1.0 GB/s', '+2 more']);
        assert.equal(gpuRowDetail(rows[1], 'moved'), '');
        assert.deepEqual(gpuRouteLines(rows[1]), []);
        // The routes are not for the GPU time.
        assert.equal(gpuRowDetail(gpuWorkRows(root, 'base', 'time')[0], 'time'), '180 B at 2.0 GB/s');
    };
    check(tree);
    // The two copy operations become one frame.
    check(gpuDropFrames(tree, node => node.frametype === 'native'));

    const one = gpuWorkRows(frame('root', undefined, [copy([route('pageable', 'device', 8, 4)])]), 'base', 'moved')[0];
    one.calls = 2;
    assert.equal(gpuRowDetail(one, 'moved'), 'pageable → device · 2 calls · mean 4 B');
});

test('gpuRowBreakdown lists the variants and the launch dimensions of a row', () => {
    const rows = sortGPURows(gpuWorkRows(gpuTree(), 'base', 'time'), 'value', false);
    assert.deepEqual(rows[0].variants, [{ name: 'k<a>', value: 40, calls: 20 }, { name: 'k<b>', value: 20, calls: 0 }]);
    assert.deepEqual(gpuRowBreakdown(rows[0], 'time'), [
        {
            title: 'Variants',
            count: 2,
            total: 2,
            labels: 1,
            columns: ['Name', 'GPU time', 'Share', 'Calls', 'Mean'],
            lines: [['k<a>', '40 ns', '66.7%', '20', '2 ns'], ['k<b>', '20 ns', '33.3%', '', '']],
        },
        {
            title: 'Grid · block',
            count: 2,
            total: 5,
            labels: 2,
            columns: ['Grid', 'Block', 'GPU time', 'Share'],
            lines: [['8×1×1', '64×1×1', '40 ns', '66.7%'], ['4×1×1', '64×1×1', '20 ns', '33.3%']],
        },
    ]);
    // One variant, no dimensions and no routes.
    assert.deepEqual(gpuRowBreakdown(rows[1], 'time'), []);
    assert.deepEqual(gpuRowBreakdown(rows[2], 'time'), []);

    // The server did not send all dimensions.
    const limited = gpuWorkRows(frame('root', undefined, [
        frame('k', 'cuda', [], {
            kind: 'kernel', time: 100, calls: 10, otherShapes: 5,
            shapes: [{ grid: '2x1x1', block: '32x1x1', time: 70, calls: 4 }, { grid: '4x1x1', block: '32x1x1', time: 0, calls: 1 }],
        }),
    ]), 'base', 'time')[0];
    assert.deepEqual(gpuRowBreakdown(limited, 'time'), [{
        title: 'Grid · block',
        count: 1,
        total: 6,
        labels: 2,
        columns: ['Grid', 'Block', 'GPU time', 'Share', 'Calls', 'Mean'],
        lines: [['2×1×1', '32×1×1', '70 ns', '70.0%', '4', '18 ns'], ['other', '', '30 ns', '30.0%', '6', '5 ns']],
    }]);
});

test('gpuRowBreakdown lists the routes of the data moved', () => {
    const work = {
        kind: 'mem', time: 70, bytes: 200,
        routes: [{ src: 'pinned', dst: 'device', bytes: 120, time: 20 }, { src: 'pageable', dst: 'device', bytes: 60, time: 0 }],
    };
    const tree = frame('root', undefined, [frame('memcpy:HtoD', 'cuda', [], work)]);
    assert.deepEqual(gpuRowBreakdown(gpuWorkRows(tree, 'base', 'moved')[0], 'moved'), [{
        title: 'Source → destination',
        count: 2,
        total: 2,
        labels: 1,
        columns: ['Source → destination', 'Data moved', 'Share', 'GPU time', 'Rate'],
        lines: [
            ['pinned → device', '120 B', '60.0%', '20 ns', '6.0 GB/s'],
            ['pageable → device', '60 B', '30.0%', '', ''],
            ['other', '20 B', '10.0%', '', ''],
        ],
    }]);
    // The routes have bytes. Thus they are not for the GPU time.
    assert.deepEqual(gpuRowBreakdown(gpuWorkRows(tree, 'base', 'time')[0], 'time'), []);

    work.calls = 12;
    work.routes[0].calls = 8;
    work.routes[1].calls = 4;
    const withCalls = gpuRowBreakdown(gpuWorkRows(tree, 'base', 'moved')[0], 'moved')[0];
    assert.deepEqual(withCalls.columns, ['Source → destination', 'Data moved', 'Share', 'GPU time', 'Rate', 'Calls', 'Mean size']);
    assert.deepEqual(withCalls.lines, [
        ['pinned → device', '120 B', '60.0%', '20 ns', '6.0 GB/s', '8', '15 B'],
        ['pageable → device', '60 B', '30.0%', '', '', '4', '15 B'],
        ['other', '20 B', '10.0%', '', '', '', ''],
    ]);
});
