export type FrameTransport = {
    send: (message: string) => void;
    close: (graceful?: boolean) => void;
};

type Callbacks = {
    open: () => void;
    message: (text: string) => void;
    end: (reason: string) => void;
};

type NativeSocket = {
    open: (host: string, port: number) => boolean;
    send: (text: string) => boolean;
    poll: () => boolean;
    receive: () => string;
    close: () => void;
};

export function openFrameTransport(url: string, callbacks: Callbacks): FrameTransport {
    if (url.startsWith('kcp://')) return openKcp(url, callbacks);

    const socket = new WebSocket(url);
    socket.onopen = callbacks.open;
    socket.onmessage = event => {
        if (typeof event.data === 'string') callbacks.message(event.data);
        else callbacks.end('invalid_frame');
    };
    socket.onerror = () => callbacks.end('connection_failed');
    socket.onclose = () => callbacks.end('connection_closed');
    return {
        send: message => socket.send(message),
        close: graceful => {
            socket.onopen = socket.onmessage = socket.onerror = socket.onclose = null;
            if (graceful && socket.readyState === WebSocket.OPEN) {
                try {
                    socket.send('{"type":"leave"}');
                } catch {
                    // 连接失效时仍要关闭传输。
                }
            }
            if (socket.readyState < WebSocket.CLOSING) socket.close();
        },
    };
}

function openKcp(url: string, callbacks: Callbacks): FrameTransport {
    const address = /^kcp:\/\/(?:\[([^\]]+)\]|([^:/?#\s]+)):(\d+)$/.exec(url);
    const port = Number(address?.[3]);
    if (!address || !Number.isInteger(port) || port < 1 || port > 65535) {
        throw new Error('invalid_kcp_address');
    }
    const NativeKcp = (globalThis as typeof globalThis & {
        QuickGameFrameKcp?: new () => NativeSocket;
    }).QuickGameFrameKcp;
    if (!NativeKcp) throw new Error('kcp_unavailable');
    const socket = new NativeKcp();
    if (!socket.open(address[1] ?? address[2], port)) throw new Error('connection_failed');

    let closed = false;
    let opened = false;
    let heartbeatAt = Date.now() + 2000;
    const timer = setInterval(() => {
        if (!opened) {
            opened = true;
            callbacks.open();
        }
        if (closed) return;
        const now = Date.now();
        if (now >= heartbeatAt) {
            heartbeatAt = now + 2000;
            if (!socket.send('{"type":"ping"}')) {
                callbacks.end('connection_failed');
                return;
            }
        }
        if (!socket.poll()) {
            callbacks.end('connection_failed');
            return;
        }
        for (let i = 0; i < 128 && !closed; i++) {
            const message = socket.receive();
            if (!message) break;
            callbacks.message(message);
        }
    }, 10);
    return {
        send: message => {
            if (!socket.send(message)) throw new Error('connection_failed');
        },
        close: () => {
            if (closed) return;
            closed = true;
            clearInterval(timer);
            socket.close();
        },
    };
}
