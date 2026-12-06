import { AudioClip, AudioSource, Node, resources, sys } from 'cc';

const volumes = {
    click: 0.33, shot: 0.16, hurt: 0.37, pickup: 0.23, supply: 0.34,
    blast: 0.38, upgrade: 0.4, boss: 0.42, won: 0.45, lost: 0.4,
} as const;
type Sound = keyof typeof volumes;

const muteKey = 'pj0.sound-muted';
const clips = new Map<Sound, AudioClip>();
let source: AudioSource | undefined;
let muted = false;

export function initGameAudio(parent: Node): void {
    source = parent.addComponent(AudioSource);
    source.playOnAwake = false;
    try {
        muted = sys.localStorage.getItem(muteKey) === '1';
    } catch {
        // 存储不可用时仍可在本次会话静音。
    }
    for (const sound of Object.keys(volumes) as Sound[]) {
        if (clips.has(sound)) continue;
        resources.load(`audio/${sound}`, AudioClip, (error, clip) => {
            if (!error) clips.set(sound, clip);
        });
    }
}

export function playSound(sound: Sound): void {
    const clip = clips.get(sound);
    if (!muted && clip && source?.isValid && source.enabledInHierarchy) {
        source.playOneShot(clip, volumes[sound]);
    }
}

export function soundLabel(): string {
    return muted ? '音效：关' : '音效：开';
}

export function toggleGameAudio(): void {
    muted = !muted;
    try {
        sys.localStorage.setItem(muteKey, muted ? '1' : '0');
    } catch {
        // 保留本次会话的设置。
    }
    playSound('click');
}
