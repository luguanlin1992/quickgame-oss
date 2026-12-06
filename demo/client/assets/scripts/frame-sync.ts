import { openFrameTransport } from './frame-transport';
import type { FrameTransport } from './frame-transport';
import type { GameSocket } from './game-socket';
import { CommandGetFrameSyncEndpoints } from './generated/commands';
import { GetFrameSyncEndpointsRequestSchema, GetFrameSyncEndpointsResponseSchema } from './generated/framesync_pb';

export type Frame = { frame: number; inputs: [number, number] };
type Input = { type: 'input'; frame: number; input: number };
type Entry = ({ type: 'create'; selection: string } | { type: 'join'; code: string }) & { password?: string };
export type WaitingRoom = { code: string; selection: string; requiresPassword: boolean };
export type DiscoveredRoom = WaitingRoom & { url: string };
type StreamCallbacks = {
    sample: () => number;
    send: (input: Input) => void;
    onFrame: (frame: Frame) => void;
    onWaiting?: (code: string) => void;
    onPrepare?: (selection: string) => void;
    onStart?: (slot: 0 | 1, code: string) => void;
    onEnd?: (reason: string) => void;
};

export async function requestFrameSyncUrls(game: Pick<GameSocket, 'request'>, useKcp: boolean): Promise<string[]> {
    const endpoints = await game.request(CommandGetFrameSyncEndpoints,
        GetFrameSyncEndpointsRequestSchema, {}, GetFrameSyncEndpointsResponseSchema);
    const instances = endpoints.instances.length ? endpoints.instances : [endpoints];
    const scheme = useKcp ? /^kcp:\/\// : /^wss?:\/\//;
    const urls = instances.map(instance => useKcp ? instance.kcpUrl : instance.websocketUrl).filter(url => scheme.test(url));
    if (!urls.length) throw new Error('当前没有可用的帧同步服务');
    // Cocos 的 Web 构建按数组展开运算符转换，Set 需要显式转为数组。
    return Array.from(new Set(urls));
}

export async function listDiscoveredRooms(urls: readonly string[]): Promise<{ urls: string[]; rooms: DiscoveredRoom[] }> {
    const results = await Promise.allSettled(urls.map(async url => ({ url, rooms: await listWaitingRooms(url) })));
    const available = results.flatMap(result => result.status === 'fulfilled' ? [result.value] : []);
    if (!available.length) throw new Error('房间列表读取失败，请刷新重试');
    return {
        urls: available.map(instance => instance.url),
        rooms: available.flatMap(({ url, rooms }) => rooms.map(room => ({ ...room, url }))),
    };
}

export function validRoomCode(value: unknown): value is string {
    return typeof value === 'string' && /^[0-9a-f]{12}$/.test(value);
}

function inputValue(value: unknown): value is number {
    return typeof value === 'number' && Number.isInteger(value) && value >= 0 && value <= 65535;
}

function isWaitingRoom(value: unknown): value is WaitingRoom {
    if (!value || typeof value !== 'object') return false;
    const room = value as Partial<WaitingRoom>;
    return validRoomCode(room.code) && typeof room.selection === 'string' && typeof room.requiresPassword === 'boolean';
}

export function listWaitingRooms(url: string): Promise<WaitingRoom[]> {
    return new Promise((resolve, reject) => {
        let socket: FrameTransport;
        const finish = (rooms?: WaitingRoom[]): void => {
            clearTimeout(timer);
            socket.close();
            if (rooms) resolve(rooms);
            else reject(new Error('读取房间列表失败'));
        };
        socket = openFrameTransport(url, {
            open: () => {
                try {
                    socket.send('{"type":"list"}');
                } catch {
                    finish();
                }
            },
            message: text => {
                try {
                    const message = JSON.parse(text);
                    if (message?.type === 'rooms' && Array.isArray(message.rooms) && message.rooms.every(isWaitingRoom)) {
                        finish(message.rooms);
                        return;
                    }
                } catch {
                    // 统一按列表读取失败处理无效响应。
                }
                finish();
            },
            end: () => finish(),
        });
        const timer = setTimeout(() => finish(), 7000);
    });
}

/** 只接受有序帧。接收一帧后，为未来的目标帧采样一次本地操作。 */
export class FrameStream {
    private phase: 'entering' | 'waiting' | 'preparing' | 'playing' | 'ended' = 'entering';
    private next = 1;
    private lead = 0;

    constructor(private readonly callbacks: StreamCallbacks) {}

    receive(data: string): void {
        const msg = JSON.parse(data);
        if (msg && this.phase !== 'ended') {
            switch (msg.type) {
                case 'waiting':
                    if (this.phase !== 'entering' || !validRoomCode(msg.code)) break;
                    this.phase = 'waiting';
                    this.callbacks.onWaiting?.(msg.code);
                    return;
                case 'prepare':
                    if ((this.phase !== 'entering' && this.phase !== 'waiting') ||
                        typeof msg.selection !== 'string') break;
                    this.phase = 'preparing';
                    this.callbacks.onPrepare?.(msg.selection);
                    return;
                case 'start':
                    if (this.phase !== 'preparing' ||
                        (msg.slot !== 0 && msg.slot !== 1) ||
                        !Number.isInteger(msg.lead) || msg.lead < 1 || msg.lead > 7 ||
                        !validRoomCode(msg.code)) break;
                    this.phase = 'playing';
                    this.lead = msg.lead;
                    this.callbacks.onStart?.(msg.slot, msg.code);
                    this.sendInput(1);
                    return;
                case 'frame':
                    if (this.phase !== 'playing' || msg.frame !== this.next ||
                        !Array.isArray(msg.inputs) || msg.inputs.length !== 2 || !msg.inputs.every(inputValue)) break;
                    this.next++;
                    this.callbacks.onFrame({ frame: msg.frame, inputs: msg.inputs });
                    this.sendInput(this.next);
                    return;
                case 'end':
                case 'error':
                    if (typeof msg.reason !== 'string') break;
                    this.phase = 'ended';
                    this.callbacks.onEnd?.(msg.reason);
                    return;
            }
        }
        throw new Error('帧同步消息无效或帧号不连续');
    }

    private sendInput(baseFrame: number): void {
        this.callbacks.send({ type: 'input', frame: baseFrame + this.lead, input: this.callbacks.sample() });
    }
}

export class FrameSocket {
    private socket?: FrameTransport;
    private timer?: ReturnType<typeof setTimeout>;

    constructor(private readonly events: Omit<StreamCallbacks, 'send' | 'onPrepare'> & {
        onPrepare: (selection: string) => Promise<void>;
    }) {}

    connect(url: string, entry: Entry): void {
        this.close();
        let socket: FrameTransport;
        const end = (reason: string): void => {
            if (this.socket !== socket) return;
            this.close();
            this.events.onEnd?.(reason);
        };
        const send = (message: Input | Entry | { type: 'ready' }): void => {
            if (this.socket !== socket) return;
            try {
                socket.send(JSON.stringify(message));
            } catch {
                end('connection_failed');
            }
        };
        const stream = new FrameStream({
            ...this.events,
            send,
            onWaiting: code => {
                this.timeout(() => end('waiting_timeout'), 125000);
                this.events.onWaiting?.(code);
            },
            onPrepare: selection => {
                this.timeout(() => end('prepare_timeout'), 16000);
                void this.events.onPrepare(selection).then(() => send({ type: 'ready' }))
                    .catch(error => end(error instanceof Error ? error.message : 'prepare_failed'));
            },
            onStart: (slot, code) => {
                this.timeout(() => end('connection_timeout'), 6000);
                this.events.onStart?.(slot, code);
            },
            onFrame: frame => {
                this.timeout(() => end('connection_timeout'), 6000);
                this.events.onFrame(frame);
            },
            onEnd: end,
        });
        try {
            socket = openFrameTransport(url, {
                open: () => send(entry),
                message: text => {
                    if (this.socket !== socket) return;
                    try {
                        stream.receive(text);
                    } catch {
                        end('invalid_frame');
                    }
                },
                end,
            });
        } catch (error) {
            this.events.onEnd?.(url.startsWith('kcp://') && error instanceof Error ? error.message : 'connection_failed');
            return;
        }
        this.socket = socket;
        this.timeout(() => end('connection_timeout'), 7000);
    }

    close(graceful = false): void {
        clearTimeout(this.timer);
        const socket = this.socket;
        this.socket = undefined;
        socket?.close(graceful);
    }

    private timeout(callback: () => void, ms: number): void {
        clearTimeout(this.timer);
        this.timer = setTimeout(callback, ms);
    }
}

