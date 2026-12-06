const assert = require('node:assert/strict');
const test = require('node:test');
const { FrameSocket, FrameStream, listWaitingRooms, listDiscoveredRooms, requestFrameSyncUrls } = require('../temp/wire-test/frame-sync.js');

test('进入合作时查询游戏服并按平台选用它返回的地址', async () => {
    const requests = [];
    const a = { websocketUrl: 'wss://game.example.com:50006/ws', kcpUrl: 'kcp://game.example.com:50006' };
    const b = { websocketUrl: 'wss://other.example.com:50006/ws', kcpUrl: 'kcp://other.example.com:50006' };
    const replies = [{ ...a, instances: [a, b, a] }, { ...a, instances: [a, b] }, { ...b, instances: [] },
        { websocketUrl: '', kcpUrl: '', instances: [] }, { websocketUrl: b.websocketUrl, kcpUrl: '', instances: [] }];
    const game = { request(command, input, value, output) {
        requests.push([command, input.typeName, value, output.typeName]);
        return Promise.resolve(replies.shift());
    } };
    assert.deepEqual(await requestFrameSyncUrls(game, false), [a.websocketUrl, b.websocketUrl]);
    assert.deepEqual(await requestFrameSyncUrls(game, true), [a.kcpUrl, b.kcpUrl]);
    assert.deepEqual(await requestFrameSyncUrls(game, false), [b.websocketUrl]);
    await assert.rejects(() => requestFrameSyncUrls(game, false), /帧同步/);
    await assert.rejects(() => requestFrameSyncUrls(game, true), /帧同步/);
    assert.deepEqual(requests, Array.from({ length: 5 }, () => [
        1012001, 'pj0.v1.GetFrameSyncEndpointsRequest', {}, 'pj0.v1.GetFrameSyncEndpointsResponse',
    ]));
});

test('合并可用实例的房间并保留各房间的连接地址', async (t) => {
    const a = 'wss://a.example.com/ws';
    const b = 'wss://b.example.com/ws';
    const offline = 'wss://offline.example.com/ws';
    const room = { code: '123456789abc', selection: 'coop-v3:1001:abc', requiresPassword: true };
    const original = globalThis.WebSocket;
    t.after(() => { globalThis.WebSocket = original; });
    globalThis.WebSocket = class {
        constructor(url) {
            this.url = url;
            queueMicrotask(() => url === offline ? this.onerror() : this.onopen());
        }
        send(message) {
            assert.deepEqual(JSON.parse(message), { type: 'list' });
            queueMicrotask(() => this.onmessage({data: JSON.stringify({ type: 'rooms', rooms: [room] })}));
        }
    };
    assert.deepEqual(await listDiscoveredRooms([a, offline, b]), {
        urls: [a, b], rooms: [{ ...room, url: a }, { ...room, url: b }],
    });
    await assert.rejects(() => listDiscoveredRooms([offline]), /房间/);
});

test('WebSocket 主动离房时先发送 leave，再关闭连接', async (t) => {
    const history = [];
    const restore = globalThis.WebSocket;
    t.after(() => { globalThis.WebSocket = restore; });
    globalThis.WebSocket = class {
        static OPEN = 1;
        static CLOSING = 2;
        readyState = 1;
        constructor() { queueMicrotask(() => this.onopen()); }
        send(text) { history.push(JSON.parse(text).type); }
        close() { history.push('close'); }
    };
    const connection = new FrameSocket({});
    for (const graceful of [true, false]) {
        connection.connect('ws://example.test/ws', { type: 'join', code: '123456789abc' });
        await new Promise(resolve => queueMicrotask(resolve));
        connection.close(graceful);
    }
    assert.deepEqual(history, ['join', 'leave', 'close', 'join', 'close']);
});

test('input is scheduled ahead and a missing frame never advances the simulation', () => {
    const sent = [];
    const frames = [];
    const stream = new FrameStream({
        sample: () => 17,
        send: input => sent.push(input),
        onFrame: frame => frames.push(frame),
    });
    stream.receive('{"type":"prepare","selection":"coop-v1:4:abc"}');
    stream.receive('{"type":"start","slot":0,"lead":3,"code":"123456789abc"}');
    stream.receive('{"type":"frame","frame":1,"inputs":[0,0]}');
    assert.deepEqual(sent, [
        { type: 'input', frame: 4, input: 17 },
        { type: 'input', frame: 5, input: 17 },
    ]);
    assert.throws(() => stream.receive('{"type":"frame","frame":3,"inputs":[17,0]}'));
    assert.equal(frames.length, 1);
});

test('native rooms and frames use the KCP bridge', async (t) => {
    const sessions = [];
    const opened = [];
    const closed = [];
    globalThis.QuickGameFrameKcp = class {
        constructor() {
            this.sent = [];
            this.responses = [];
            sessions.push(this);
        }
        open(host, port) {
            opened.push([host, port]);
            return true;
        }
        send(text) {
            const msg = JSON.parse(text);
            this.sent.push(msg);
            if (msg.type === 'list') {
                this.responses.push({ type: 'rooms', rooms: [{
                    code: '123456789abc', selection: 'coop-v3:1001:abc', requiresPassword: true,
                }] });
            }
            if (msg.type === 'join') this.responses.push({ type: 'prepare', selection: 'coop-v3:1001:abc' });
            if (msg.type === 'ready') this.responses.push({ type: 'start', slot: 1, lead: 3, code: '123456789abc' });
            if (msg.type === 'input') this.responses.push({ type: 'frame', frame: 1, inputs: [5, 9] });
            return true;
        }
        poll() { return true; }
        receive() { return this.responses.length ? JSON.stringify(this.responses.shift()) : ''; }
        close() { closed.push(this); }
    };
    t.after(() => { delete globalThis.QuickGameFrameKcp; });

    const url = 'kcp://127.0.0.1:9697';
    const [room] = await listWaitingRooms(url);
    assert.equal(room.requiresPassword, true);
    const received = new Promise((resolve, reject) => {
        const client = new FrameSocket({
            sample: () => 9,
            onPrepare: async selection => assert.equal(selection, room.selection),
            onFrame: frame => { client.close(); resolve(frame); },
            onEnd: reason => reject(new Error(reason)),
        });
        t.after(() => client.close());
        client.connect(url, { type: 'join', code: room.code, password: 'coop' });
    });
    assert.deepEqual(await received, { frame: 1, inputs: [5, 9] });
    assert.deepEqual(opened, [['127.0.0.1', 9697], ['127.0.0.1', 9697]]);
    assert.deepEqual(sessions[1].sent, [
        { type: 'join', code: room.code, password: 'coop' },
        { type: 'ready' },
        { type: 'input', frame: 4, input: 9 },
    ]);
    assert.deepEqual(closed, sessions);
});
