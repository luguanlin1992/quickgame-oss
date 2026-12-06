import { create, fromBinary, toBinary } from '@bufbuild/protobuf';
import { decodeResponseFrame, encodeRequestFrame, responseBody } from './game-wire';
import { CommandPing } from './generated/commands';
import { PingRequestSchema, PingResponseSchema } from './generated/ping_pb';

/** 把一个 Ping 请求编码为一条二进制 WebSocket 消息。 */
export function encodePingFrame(requestId: bigint): ArrayBuffer {
    return encodeRequestFrame(CommandPing, requestId, toBinary(PingRequestSchema, create(PingRequestSchema)));
}

/** 校验响应信封并返回服务端 Unix 毫秒时间戳。 */
export function decodePingFrame(frame: ArrayBuffer, requestId: bigint): bigint {
    const body = responseBody(decodeResponseFrame(frame), CommandPing, requestId);
    return fromBinary(PingResponseSchema, body).serverUnixMilli;
}
