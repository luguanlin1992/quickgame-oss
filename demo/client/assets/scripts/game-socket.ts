import { create, fromBinary, toBinary } from '@bufbuild/protobuf';
import type { DescMessage, MessageInitShape, MessageShape } from '@bufbuild/protobuf';
import { decodeResponseFrame, encodeRequestFrame, responseBody } from './game-wire';
import type { Envelope } from './generated/envelope_pb';

type Pending = {
    timer: ReturnType<typeof setTimeout>;
    resolve: (envelope: Envelope) => void;
    reject: (error: Error) => void;
};

export class GameSocket {
    private socket: WebSocket | null = null;
    private requestId = BigInt(0);
    private connectTimer: ReturnType<typeof setTimeout> | undefined;
    private readonly pending = new Map<bigint, Pending>();

    constructor(
        private readonly onOpen: () => void,
        private readonly onDisconnect: (message: string, retryable: boolean) => void,
    ) {}

    connect(url: string): void {
        let socket: WebSocket;
        try {
            socket = new WebSocket(url);
        } catch {
            this.onDisconnect('游戏服务地址无效，请检查配置', false);
            return;
        }
        this.socket = socket;
        socket.binaryType = 'arraybuffer';
        socket.onopen = () => {
            clearTimeout(this.connectTimer);
            this.onOpen();
        };
        socket.onmessage = (event) => this.receive(event.data);
        socket.onerror = () => this.disconnect('连接失败');
        socket.onclose = () => this.disconnect('连接已关闭');
        this.connectTimer = setTimeout(() => this.disconnect('连接超时'), 5000);
    }

    async request<I extends DescMessage, O extends DescMessage>(
        command: number, input: I, value: MessageInitShape<I>, output: O,
    ): Promise<MessageShape<O>> {
        const socket = this.socket;
        if (socket?.readyState !== WebSocket.OPEN) {
            throw new Error('请先连接服务端');
        }
        const requestId = ++this.requestId;
        const frame = encodeRequestFrame(command, requestId, toBinary(input, create(input, value)));
        const envelope = await new Promise<Envelope>((resolve, reject) => {
            const timer = setTimeout(() => this.disconnect('请求超时'), 5000);
            this.pending.set(requestId, { timer, resolve, reject });
            try {
                socket.send(frame);
            } catch {
                this.disconnect('发送请求失败');
            }
        });
        return fromBinary(output, responseBody(envelope, command, requestId));
    }

    close(message = '连接已关闭'): void {
        clearTimeout(this.connectTimer);
        const socket = this.socket;
        this.socket = null;
        if (socket) {
            socket.onopen = socket.onmessage = socket.onerror = socket.onclose = null;
            socket.close();
        }
        for (const request of this.pending.values()) {
            clearTimeout(request.timer);
            request.reject(new Error(message));
        }
        this.pending.clear();
    }

    private receive(data: unknown): void {
        try {
            if (!(data instanceof ArrayBuffer)) {
                throw new Error('收到非二进制响应');
            }
            const envelope = decodeResponseFrame(data);
            const request = this.pending.get(envelope.requestId);
            if (!request) {
                throw new Error('响应与请求不匹配');
            }
            this.pending.delete(envelope.requestId);
            clearTimeout(request.timer);
            request.resolve(envelope);
        } catch (error) {
            this.disconnect(error instanceof Error ? error.message : '解析响应失败');
        }
    }

    private disconnect(message: string): void {
        this.close(message);
        this.onDisconnect(message, true);
    }
}
