const assert = require('node:assert/strict');
const test = require('node:test');
const { create, fromBinary, toBinary } = require('@bufbuild/protobuf');
const { EnvelopeSchema } = require('../temp/wire-test/generated/envelope_pb.js');
const { PingResponseSchema } = require('../temp/wire-test/generated/ping_pb.js');
const { encodePingFrame, decodePingFrame } = require('../temp/wire-test/ping-wire.js');

test('Ping 请求携带大端帧长和请求序号', () => {
    const frame = encodePingFrame(7n);
    assert.equal(new DataView(frame).getUint32(0), frame.byteLength - 4);
    const envelope = fromBinary(EnvelopeSchema, new Uint8Array(frame, 4));
    assert.equal(envelope.protocolVersion, 1);
    assert.equal(envelope.command, 1006001);
    assert.equal(envelope.requestId, 7n);
    assert.equal(envelope.kind, 1);
    assert.equal(envelope.body.length, 0);
});

test('Ping 响应检查帧长和请求序号并解析服务器时间', () => {
    const payload = toBinary(PingResponseSchema, create(PingResponseSchema, { serverUnixMilli: 1700000000000n }));
    const packet = toBinary(EnvelopeSchema, create(EnvelopeSchema, {
        protocolVersion: 1,
        command: 1006001,
        requestId: 7n,
        kind: 2,
        body: payload,
    }));
    const frame = new ArrayBuffer(4 + packet.length);
    new DataView(frame).setUint32(0, packet.length);
    new Uint8Array(frame, 4).set(packet);

    assert.equal(decodePingFrame(frame, 7n), 1700000000000n);
    assert.throws(() => decodePingFrame(frame, 8n), /请求不匹配/);
    assert.throws(() => decodePingFrame(frame.slice(0, -1), 7n), /帧长度/);
});

test('账号请求沿用心跳帧格式并保留 Protobuf 请求内容', () => {
    const { encodeRequestFrame, decodeResponseFrame, responseBody } = require('../temp/wire-test/game-wire.js');
    const { QuickLoginRequestSchema, QuickLoginResponseSchema } = require('../temp/wire-test/generated/account_pb.js');
    const { CommandQuickLogin } = require('../temp/wire-test/generated/commands.js');
    const request = create(QuickLoginRequestSchema, { username: '测试用户' });
    const frame = encodeRequestFrame(CommandQuickLogin, 8n, toBinary(QuickLoginRequestSchema, request));
    assert.equal(new DataView(frame).getUint32(0), frame.byteLength - 4);
    const envelope = fromBinary(EnvelopeSchema, new Uint8Array(frame, 4));
    assert.equal(envelope.command, CommandQuickLogin);
    assert.equal(envelope.requestId, 8n);
    assert.equal(envelope.kind, 1);
    assert.equal(fromBinary(QuickLoginRequestSchema, envelope.body).username, '测试用户');

    const payload = toBinary(QuickLoginResponseSchema, create(QuickLoginResponseSchema, { roleName: '小鹿' }));
    const response = toBinary(EnvelopeSchema, create(EnvelopeSchema, {
        protocolVersion: 1, command: CommandQuickLogin, requestId: 8n, kind: 2, body: payload,
    }));
    const responseFrame = new ArrayBuffer(4 + response.length);
    new DataView(responseFrame).setUint32(0, response.length);
    new Uint8Array(responseFrame, 4).set(response);
    const decoded = decodeResponseFrame(responseFrame);
    assert.throws(() => responseBody(decoded, CommandQuickLogin, 9n), /请求不匹配/);
    assert.throws(() => responseBody({ ...decoded, code: 7 }, CommandQuickLogin, 8n), /错误码 7/);
    assert.equal(fromBinary(QuickLoginResponseSchema, responseBody(decoded, CommandQuickLogin, 8n)).roleName, '小鹿');
});
