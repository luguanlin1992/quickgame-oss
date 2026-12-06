import type { BattleEffect, EffectKind } from './campaign-battle';

const cues = {
    shot: { sound: 'shot', interval: 0.18 },
    hurt: { sound: 'hurt', interval: 0.32 },
    pickup: { sound: 'pickup', interval: 0.26 },
    heal: { sound: 'supply', interval: 0.35 },
    magnet: { sound: 'supply', interval: 0.35 },
    chest: { sound: 'supply', interval: 0.35 },
    bomb: { sound: 'blast', interval: 0.45 },
    slam: { sound: 'blast', interval: 0.45 },
    upgrade: { sound: 'upgrade', interval: 0.4 },
    evolution: { sound: 'upgrade', interval: 0.4 },
    boss: { sound: 'boss', interval: 0.8 },
} as const satisfies Partial<Record<EffectKind, { sound: string; interval: number }>>;

type BattleSound = typeof cues[keyof typeof cues]['sound'];
const effectCues: Partial<Record<EffectKind, { sound: BattleSound; interval: number }>> = cues;

export class BattleSounds {
    private seen = new WeakSet<BattleEffect>();
    private readonly lastPlayed = new Map<BattleSound, number>();

    reset(): void {
        this.seen = new WeakSet();
        this.lastPlayed.clear();
    }

    update(effects: readonly BattleEffect[], now: number, play: (sound: BattleSound) => void): void {
        for (const effect of effects) {
            const cue = effectCues[effect.kind];
            if (!cue || this.seen.has(effect)) continue;
            this.seen.add(effect);
            if (now - effect.start > 0.22 || now - (this.lastPlayed.get(cue.sound) ?? -Infinity) < cue.interval) continue;
            this.lastPlayed.set(cue.sound, now);
            play(cue.sound);
        }
    }
}
