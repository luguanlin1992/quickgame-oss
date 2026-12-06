import { Color, Graphics } from 'cc';
import { line, ring, tint } from './campaign-effects';
import { circle, rect } from './camp-view';

const themes = [
    { floor: '#203638', paint: '#63958E', lights: ['#30E9CA', '#E4BA52'], layout: 'canals' },
    { floor: '#362D2B', paint: '#B38764', lights: ['#FFAA46', '#CE6D52'], layout: 'tracks' },
    { floor: '#31283A', paint: '#A489A9', lights: ['#B785FF', '#55DAB0'], layout: 'beds' },
    { floor: '#263744', paint: '#8FAFC8', lights: ['#6CDBFF', '#7196FF'], layout: 'radar' },
    { floor: '#35282B', paint: '#AA7467', lights: ['#FF7B37', '#FFCB56'], layout: 'furnace' },
    { floor: '#2A2D43', paint: '#8392BD', lights: ['#8874FF', '#4EC5FF'], layout: 'circuits' },
    { floor: '#2E2939', paint: '#A680A2', lights: ['#F568BA', '#BE92FF'], layout: 'gate' },
] as const;

export const campaignTerrain = (id: number) => themes[id - 4];

/** 地表标线和嵌入式设施。所有绘制元素均可通行，保持生存战的走位空间。 */
export function drawCampaignTerrain(g: Graphics, theme: typeof themes[number]): void {
    const accent = new Color(theme.paint);
    const trim = tint(accent, 0.38);
    const tile = tint(accent, 0.10);
    const fill = new Color(theme.floor);
    const light = new Color(theme.lights[0]);
    const stroke = (x1: number, y1: number, x2: number, y2: number, w = 2, color = trim) =>
        line(g, { x: x1, y: y1 }, { x: x2, y: y2 }, w, color);
    const panel = (x: number, y: number, w: number, h: number) => {
        rect(g, x, y, w, h, trim, 4);
        rect(g, x + 2, y + 2, w - 4, h - 4, fill, 3);
    };
    for (let y = -245; y < 255; y += 28) stroke(-196, y, 196, y, 1, tile);
    for (const side of [-1, 1]) {
        stroke(side * 188, -255, side * 188, 255, 3);
        for (let y = -230; y < 250; y += 46) {
            rect(g, side * 177 - 3, y, 6, 10, trim, 2);
            rect(g, side * 177 - 1, y + 2, 2, 6, tint(light, 0.56), 1);
        }
    }

    switch (theme.layout) {
        case 'canals':
            for (const x of [-146, 112]) {
                rect(g, x, -255, 34, 510, new Color('#172E37'), 4);
                for (const dx of [0, 34]) stroke(x + dx, -255, x + dx, 255);
                for (let y = -226; y <= 226; y += 32) stroke(x + 5, y, x + 28, y + 4, 1, trim);
                for (const y of [-164, 16, 155]) panel(x - 13, y, 60, 26);
            }
            break;
        case 'tracks':
            for (const x of [-76, 64]) {
                for (let y = -244; y < 245; y += 20) stroke(x - 22, y, x + 22, y, 4, tile);
                for (const dx of [-14, 14]) stroke(x + dx, -254, x + dx, 254, 3);
            }
            for (const x of [-156, 126]) for (const y of [-170, 105]) panel(x, y, 34, 54);
            break;
        case 'beds':
            for (const x of [-153, 87]) for (const y of [-200, -90, 26, 137]) {
                panel(x, y, 66, 64);
                for (let i = 0; i < 5; i++) {
                    const cx = x + 14 + i * 10, cy = y + 20 + i % 2 * 22;
                    circle(g, cx, cy, 10, tile);
                    circle(g, cx, cy, 3.5, tint(light, 0.35));
                }
            }
            stroke(-119, -242, -119, 242, 2, tile);
            stroke(120, -242, 120, 242, 2, tile);
            break;
        case 'radar':
            for (const radius of [44, 84, 125, 164]) ring(g, 0, 24, radius, 2, trim);
            for (let i = 0; i < 8; i++) {
                const a = i * Math.PI / 4;
                stroke(30 * Math.cos(a), 24 + 30 * Math.sin(a), 165 * Math.cos(a), 24 + 165 * Math.sin(a), 1, tile);
            }
            for (const y of [-218, 202]) for (const x of [-145, 103]) panel(x, y, 42, 23);
            break;
        case 'furnace':
            for (const y of [-157, 128]) {
                rect(g, -175, y, 350, 28, new Color('#502C29'), 3);
                stroke(-175, y + 14, 175, y + 14, 4, tint(light, 0.45));
                for (const x of [-122, -24, 78]) panel(x, y - 12, 44, 52);
            }
            for (const x of [-125, 125]) for (const y of [-217, 219]) {
                ring(g, x, y, 23, 4, trim);
                ring(g, x, y, 15, 2, tint(light, 0.32));
            }
            break;
        case 'circuits':
            for (const side of [-1, 1]) for (let i = 0; i < 3; i++) {
                const x = side * (48 + 43 * i), y = (i - 1) * 132;
                stroke(x, -side * 244, x, y);
                stroke(x, y, -x, y);
                ring(g, -x, y, 8, 2, trim);
                circle(g, -x, y, 3, tint(light, 0.6));
            }
            break;
        case 'gate':
            for (const side of [-1, 1]) {
                stroke(side * 154, 215, side * 68, 151, 4);
                stroke(side * 68, 151, side * 68, -234, 3);
                for (let y = -196; y < 150; y += 58) {
                    stroke(side * 130, y, side * 71, y + 20, 2, trim);
                    panel(side * 151 - 15, y - 8, 30, 22);
                }
            }
            for (const radius of [38, 54, 75]) ring(g, 0, 115, radius, 2, trim);
            rect(g, -30, 211, 60, 13, tint(light, 0.32), 3);
            break;
    }
}
