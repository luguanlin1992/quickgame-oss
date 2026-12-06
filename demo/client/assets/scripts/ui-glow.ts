import { builtinResMgr, gfx, Material, SpriteFrame, Texture2D } from 'cc';

let shared: { frame: SpriteFrame; material: Material | null } | undefined;
let beam: SpriteFrame | undefined;

function createLightFrame(opacity: (u: number, v: number) => number): SpriteFrame {
    const width = 64;
    const pixels = new Uint8Array(width * width * 4);
    for (let y = 0; y < width; y++) {
        for (let x = 0; x < width; x++) {
            const i = (y * width + x) * 4;
            pixels[i] = pixels[i + 1] = pixels[i + 2] = 255;
            pixels[i + 3] = Math.round(255 * opacity((x + 0.5) / width, (y + 0.5) / width));
        }
    }
    const texture = new Texture2D();
    texture.reset({ width, height: width, format: Texture2D.PixelFormat.RGBA8888 });
    texture.uploadData(pixels);
    const frame = new SpriteFrame();
    frame.texture = texture;
    frame.packable = false;
    return frame;
}

export function beamFrame(): SpriteFrame {
    return beam ??= createLightFrame((u, v) => {
        const halfSpread = 0.08 + 0.42 * u;
        const edge = Math.max(0, 1 - Math.abs(v - 0.5) / halfSpread);
        const lengthFade = Math.min(1, 16 * u, 2.4 * (1 - u));
        return edge ** 0.75 * lengthFade;
    });
}

export function glowResources(): NonNullable<typeof shared> {
    if (shared) return shared;
    const frame = createLightFrame((u, v) => Math.max(0, 1 - Math.hypot(2 * u - 1, 2 * v - 1)) ** 2.75);
    const effectAsset = builtinResMgr.get<Material>('ui-sprite-material')?.effectAsset;
    let material: Material | null = null;
    if (effectAsset) {
        material = new Material();
        material.initialize({
            effectAsset,
            defines: { USE_TEXTURE: true },
            states: { blendState: { targets: [{
                blend: true,
                blendSrc: gfx.BlendFactor.SRC_ALPHA, blendDst: gfx.BlendFactor.ONE,
                blendSrcAlpha: gfx.BlendFactor.ZERO, blendDstAlpha: gfx.BlendFactor.ONE,
            }] } },
        });
    }
    return shared = { frame, material };
}
