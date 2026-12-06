import { create, fromBinary, toBinary } from '@bufbuild/protobuf';
import { EnvelopeSchema, Kind } from './generated/envelope_pb';
import type { Envelope } from './generated/envelope_pb';

const headerSize = 4;
const maxPayloadSize = 1024 * 1024;
const protocolVersion = 1;

export class GameResponseError extends Error {
    constructor(readonly code: number) {
        super(`服务端返回错误码 ${code}`);
    }
}

export function encodeRequestFrame(command: number, requestId: bigint, body: Uint8Array): ArrayBuffer {
    const payload = toBinary(EnvelopeSchema, create(EnvelopeSchema, {
        protocolVersion, command, requestId, kind: Kind.REQUEST, body,
    }));
    const frame = new ArrayBuffer(headerSize + payload.length);
    new DataView(frame).setUint32(0, payload.length);
    new Uint8Array(frame, headerSize).set(payload);
    return frame;
}

export function decodeResponseFrame(frame: ArrayBuffer): Envelope {
    if (frame.byteLength <= headerSize || frame.byteLength > headerSize + maxPayloadSize) {
        throw new Error('帧长度无效');
    }
    const length = new DataView(frame).getUint32(0);
    if (length !== frame.byteLength - headerSize) {
        throw new Error('帧长度与消息内容不一致');
    }
    const envelope = fromBinary(EnvelopeSchema, new Uint8Array(frame, headerSize, length));
    if (envelope.protocolVersion !== protocolVersion || envelope.kind !== Kind.RESPONSE) {
        throw new Error('响应信封无效');
    }
    return envelope;
}

export function responseBody(envelope: Envelope, command: number, requestId: bigint): Uint8Array {
    if (envelope.command !== command || envelope.requestId !== requestId) {
        throw new Error('响应与请求不匹配');
    }
    if (envelope.code !== 0) {
        throw new GameResponseError(envelope.code);
    }
    return envelope.body;
}
