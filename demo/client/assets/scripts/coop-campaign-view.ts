import { BlockInputEvents, Color, EditBox, Graphics, Label, Mask, Node, Sprite, SpriteFrame, UITransform, resources } from 'cc';
import { useIOSInlineInput } from './ios-inline-input';
import { button, campHeight, campWidth, card, label, node, rect, verticalList } from './camp-view';
import { chapterFromStage } from './campaign-battle';
import type { Chapter } from './campaign-battle';
import { CampaignView } from './campaign-view';
import { CoopCampaign } from './coop-campaign';
import type { StartCampaignBattleResponse } from './generated/campaign_pb';
import { FrameSocket, listDiscoveredRooms } from './frame-sync';
import type { DiscoveredRoom } from './frame-sync';

const night = new Color('#21152F');
const purple = new Color('#36234A');
const border = new Color('#65497B');
const cream = new Color('#FFF5DF');
const gold = new Color('#FFCB65');
const muted = new Color('#D5C1E3');
const paper = new Color('#F4E6CA');
const ink = new Color('#30203A');
const inkMuted = new Color('#72586C');
const paperBorder = new Color('#D5BC98');
const roomListHeight = 266;
const stageListHeight = 152;
const rowPitch = 76;
const refreshInterval = 5;

const errors: Record<string, string> = {
    room_unavailable: '房间不存在、已满或已过期',
    invalid_password: '房间密码最多 24 个字符',
    waiting_timeout: '等待超时，请重新创建房间',
    connection_failed: '无法连接帧同步服务',
    connection_timeout: '帧同步连接超时',
    connection_closed: '帧同步连接已断开',
    peer_left: '队友已离开，本局结束',
    slow_connection: '连接过慢，本局结束',
    invalid_frame: '开战配置或同步帧不兼容',
    invalid_kcp_address: '原生帧同步地址应为 kcp://主机:端口',
    kcp_unavailable: '当前原生包缺少帧同步 KCP 插件',
    frame_limit: '已到本局时间上限',
    prepare_timeout: '准备开战超时，请重新加入',
    prepare_failed: '无法读取合作开战配置',
};

function coopSelection(selection: string): { stageId: number; version: string } | undefined {
    const match = /^coop-v3:([1-9]\d{0,9}):([0-9a-f]{64})$/.exec(selection);
    if (!match) return;
    const stageId = Number(match[1]);
    if (stageId <= 2147483647) return { stageId, version: match[2] };
}

function roomNumber(code: string): string {
    return `#${code.slice(-4).toUpperCase()}`;
}

function leftLabel(parent: Node, text: string, x: number, y: number, width: number, size: number,
    color: Color, bold = false): Label {
    const title = label(parent, text, x, y, width, size, color, bold);
    title.horizontalAlign = Label.HorizontalAlign.LEFT;
    return title;
}

function illustration(parent: Node, asset: string, x: number, y: number, width: number, height: number,
    cover = false): void {
    const clip = node(parent, asset, x, y, width, height);
    if (cover) clip.addComponent(Mask).type = Mask.Type.GRAPHICS_RECT;
    const art = node(clip, '插画', 0, 0, width, height);
    const sprite = art.addComponent(Sprite);
    sprite.sizeMode = Sprite.SizeMode.CUSTOM;
    resources.load(`${asset}/spriteFrame`, SpriteFrame, (error, frame) => {
        if (error || !art.isValid) return;
        const { width: imageWidth, height: imageHeight } = frame.originalSize;
        const fit = (cover ? Math.max : Math.min)(width / imageWidth, height / imageHeight);
        art.getComponent(UITransform)!.setContentSize(imageWidth * fit, imageHeight * fit);
        sprite.spriteFrame = frame;
    });
}

function passwordField(parent: Node, y: number, width: number, placeholder: string, light = false): EditBox {
    const frame = card(parent, 0, y, width, 42, light ? paperBorder : border, 8);
    card(frame, 0, 0, width - 2, 40, light ? cream : night, 7);
    const entry = node(frame, '密码输入框', 0, 0, width - 14, 40);
    const input = entry.addComponent(EditBox);
    input.inputMode = EditBox.InputMode.SINGLE_LINE;
    input.inputFlag = EditBox.InputFlag.PASSWORD;
    input.maxLength = 24;
    for (const text of [input.textLabel!, input.placeholderLabel!]) {
        text.node.getComponent(UITransform)!.setAnchorPoint(0, 1);
        text.fontSize = 17;
        text.lineHeight = 21;
        text.color = light ? (text === input.textLabel ? ink : inkMuted) : (text === input.textLabel ? cream : muted);
        text.overflow = Label.Overflow.CLAMP;
        text.horizontalAlign = Label.HorizontalAlign.LEFT;
        text.verticalAlign = Label.VerticalAlign.CENTER;
    }
    input.placeholder = placeholder;
    useIOSInlineInput(input, parent);
    return input;
}

type Actions = {
    home: () => void;
    endpoints: () => Promise<string[]>;
    list: () => Promise<readonly Chapter[]>;
    setup: (stageId: number) => Promise<StartCampaignBattleResponse>;
};

type RoomEntry = { code?: string; stageName: string; locked: boolean; host: boolean };

export class CoopCampaignView {
    readonly root: Node;
    private readonly lobby: Node;
    private readonly lobbyBackground: Node;
    private readonly lobbyTop: Node;
    private readonly status: Label;
    private readonly roomNotice: Label;
    private readonly stageNotice: Label;
    private readonly createPassword: EditBox;
    private readonly roomRefresh: ReturnType<typeof button>;
    private readonly stageRefresh: ReturnType<typeof button>;
    private readonly joinPage: Node;
    private readonly createPage: Node;
    private readonly tabs: ReturnType<typeof button>[];
    private readonly createRoom: ReturnType<typeof button>;
    private readonly createForm: Node;
    private readonly waitingPage: Node;
    private readonly waitingBackground: Node;
    private readonly waitingTop: Node;
    private readonly waitingBottom: Node;
    private readonly waitingStage: Label;
    private readonly waitingCode: Label;
    private readonly waitingCount: Label;
    private readonly waitingRole: Label;
    private readonly waitingPeer: Label;
    private readonly waitingPeerIcon: Label;
    private readonly waitingStatus: Label;
    private readonly roomList: ReturnType<typeof verticalList>;
    private readonly stageList: ReturnType<typeof verticalList>;
    private readonly passwordDialog: Node;
    private readonly passwordShade: Node;
    private readonly joinPassword: EditBox;
    private readonly passwordStatus: Label;
    private readonly passwordTitle: Label;
    private readonly passwordJoin: ReturnType<typeof button>;
    private readonly battlefield: CampaignView;
    private readonly connection: FrameSocket;
    private stageRows: { control: ReturnType<typeof button>['control']; mark: Label; chapter: Chapter }[] = [];
    private joinButtons: ReturnType<typeof button>[] = [];
    private chapters: readonly Chapter[] = [];
    private rooms: DiscoveredRoom[] = [];
    private passwordRoom?: DiscoveredRoom;
    private selectedStage?: Chapter;
    private entry?: RoomEntry;
    private session?: CoopCampaign;
    private snapshot?: StartCampaignBattleResponse;
    private busy = false;
    private loadingRooms = false;
    private loadingStages = false;
    private refreshIn = 0;
    private generation = 0;
    private availableUrls: string[] = [];

    constructor(parent: Node, private readonly actions: Actions) {
        this.root = node(parent, '双人合作', 0, 0, campWidth, campHeight);
        this.root.active = false;
        this.lobby = node(this.root, '合作大厅', 0, 0, campWidth, campHeight);
        this.lobbyBackground = card(this.lobby, 0, 0, campWidth, campHeight, night, 18);
        this.lobbyTop = node(this.lobby, '大厅顶部', 0, 0, campWidth, 0);
        leftLabel(this.lobbyTop, '双人合作', -95, 325, 190, 25, cream, true);
        button(this.lobbyTop, '返回营地', 137, 325, 106, 40, actions.home, purple, cream);

        const hero = card(this.lobbyTop, 0, 223, 384, 144, border, 13);
        illustration(hero, 'camp/camp', 0, 0, 380, 140, true);
        card(hero, 0, -39, 380, 62, new Color('#21152FDD'), 8);
        leftLabel(hero, '合作出战', -4, -28, 348, 27, cream, true);
        leftLabel(hero, '组队抵御怪潮，合力击败首领', -4, -53, 348, 15, gold);

        card(this.lobbyTop, 0, 114, 384, 50, border, 11);
        card(this.lobbyTop, 0, 114, 382, 48, night, 10);
        this.tabs = ['加入房间', '创建房间'].map((name, index) =>
            button(this.lobbyTop, name, index === 0 ? -94 : 94, 114, 180, 38, () => this.showTab(index), purple, cream));
        this.tabs[1].control.node.name = '创建房间页签';

        this.joinPage = card(this.lobby, 0, -106, 384, 360, paper, 13);
        this.joinPage.name = '加入房间内容';
        leftLabel(this.joinPage, '等待中的房间', -63, 151, 230, 20, ink, true);
        this.roomRefresh = button(this.joinPage, '刷新', 137, 151, 76, 36, () => void this.loadRooms(), cream, ink);
        this.roomList = verticalList(this.joinPage, '等待中的房间列表', -8, 356, roomListHeight);
        this.roomNotice = label(this.joinPage, '', 0, 16, 348, 17, inkMuted);

        this.createPage = card(this.lobby, 0, -106, 384, 360, paper, 13);
        this.createPage.name = '创建房间内容';
        leftLabel(this.createPage, '合作关卡', -63, 151, 230, 20, ink, true);
        this.stageRefresh = button(this.createPage, '刷新', 137, 151, 76, 36, () => void this.loadStages(), cream, ink);
        this.stageList = verticalList(this.createPage, '合作关卡列表', 42, 356, stageListHeight);
        this.stageNotice = label(this.createPage, '', 0, 42, 348, 17, inkMuted);
        this.createForm = node(this.createPage, '房间密码与创建按钮', 0, 0, 384, 0);
        leftLabel(this.createForm, '房间密码（选填）', -2, -53, 350, 15, ink, true);
        this.createPassword = passwordField(this.createForm, -86, 354, '留空则公开', true);
        this.createRoom = button(this.createForm, '创建房间', 0, -143, 354, 44, () => {
            if (this.selectedStage) void this.create(this.selectedStage);
        }, gold);
        this.status = label(this.lobby, '', 0, -319, 376, 16, gold, true);
        this.showTab(0);

        this.passwordDialog = node(this.lobby, '加入房间密码弹窗', 0, 0, campWidth, campHeight);
        this.passwordShade = card(this.passwordDialog, 0, 0, campWidth, campHeight, new Color(0, 0, 0, 170), 18);
        this.passwordShade.addComponent(BlockInputEvents);
        this.passwordDialog.active = false;
        const dialog = card(this.passwordDialog, 0, 32, 340, 220, purple);
        this.passwordTitle = label(dialog, '加入加密房间', 0, 72, 290, 23, cream, true);
        this.joinPassword = passwordField(dialog, 21, 290, '输入房间密码');
        this.passwordStatus = label(dialog, '', 0, -19, 290, 16, gold);
        const submitPassword = (): void => {
            if (this.busy || !this.passwordRoom) return;
            if (!this.joinPassword.string) {
                this.passwordStatus.string = '请输入房间密码';
                return;
            }
            this.passwordStatus.string = '正在加入房间…';
            this.join(this.passwordRoom, this.joinPassword.string);
        };
        button(dialog, '取消', -77, -68, 136, 40, () => {
            if (this.busy) this.returnToLobby('', true);
            else this.hidePasswordDialog();
        }, border, cream);
        this.passwordJoin = button(dialog, '加入房间', 77, -68, 136, 40, submitPassword, gold);
        this.joinPassword.node.on(EditBox.EventType.EDITING_RETURN, submitPassword, this);

        this.waitingPage = node(this.root, '合作房间等待页', 0, 0, campWidth, campHeight);
        this.waitingPage.active = false;
        this.waitingBackground = card(this.waitingPage, 0, 0, campWidth, campHeight, night, 18);
        this.waitingTop = node(this.waitingPage, '等待页顶部', 0, 0, campWidth, 0);
        illustration(this.waitingTop, 'camp/camp', 0, 110, 416, 504, true);
        const waitingShade = node(this.waitingTop, '背景遮罩', 0, 0, campWidth, campHeight).addComponent(Graphics);
        rect(waitingShade, -208, -62, 416, 425, new Color('#21152FE4'), 0);
        for (let band = 0; band < 8; band++) {
            rect(waitingShade, -208, -142 + band * 10, 416, 10, new Color(33, 21, 47, 255 - band * 3), 0);
        }
        leftLabel(this.waitingTop, '合作房间', -95, 325, 190, 24, cream, true);
        this.waitingCount = label(this.waitingTop, '', 139, 325, 100, 17, gold, true);
        illustration(this.waitingTop, 'camp/camp-map', 0, 199, 250, 166);
        this.waitingStage = label(this.waitingTop, '', 0, 102, 350, 30, cream, true);
        this.waitingCode = label(this.waitingTop, '', 0, 67, 350, 17, gold, true);

        const ownSeat = card(this.waitingPage, -96, -40, 178, 150, border, 14);
        card(ownSeat, 0, 0, 176, 148, purple, 13);
        const ownBadge = card(ownSeat, 0, 33, 46, 46, new Color('#71549A'), 23);
        label(ownBadge, '你', 0, 0, 40, 20, cream, true);
        this.waitingRole = label(ownSeat, '', 0, -12, 150, 18, cream, true);
        label(ownSeat, '已入队', 0, -42, 150, 15, muted);
        const peerSeat = card(this.waitingPage, 96, -40, 178, 150, border, 14);
        card(peerSeat, 0, 0, 176, 148, night, 13);
        const peerBadge = card(peerSeat, 0, 33, 46, 46, purple, 23);
        this.waitingPeerIcon = label(peerBadge, '＋', 0, 0, 40, 20, muted, true);
        label(peerSeat, '队友', 0, -12, 150, 18, cream, true);
        this.waitingPeer = label(peerSeat, '', 0, -42, 150, 15, muted);
        this.waitingBottom = node(this.waitingPage, '等待页底部', 0, 0, campWidth, 0);
        this.waitingStatus = label(this.waitingBottom, '', 0, -153, 366, 21, gold, true);
        label(this.waitingBottom, '两人到齐后自动开战', 0, -185, 366, 15, muted);
        button(this.waitingBottom, '取消等待', 0, -236, 370, 47, () => this.returnToLobby('', true), purple, cream);

        this.battlefield = new CampaignView(this.root, {
            leave: () => this.returnToLobby('', true),
            start: () => {},
            clear: () => {},
        });
        this.connection = new FrameSocket({
            sample: () => this.battlefield.sampleCoop(),
            onWaiting: code => {
                if (!this.entry) return;
                this.entry.code = code;
                this.showWaiting(false);
            },
            onPrepare: async selection => {
                const generation = this.generation;
                this.hidePasswordDialog();
                const details = coopSelection(selection);
                if (!details) throw new Error('合作房间版本或关卡无效');
                this.showWaiting(true);
                const { stageId, version } = details;
                const snapshot = this.snapshot ?? await this.actions.setup(stageId);
                if (generation !== this.generation) return;
                if (snapshot.stage?.id !== stageId || snapshot.configVersion !== version) {
                    throw new Error('双方关卡配置版本不同，请刷新后重试');
                }
                this.snapshot = snapshot;
                this.waitingStage.string = snapshot.stage.name;
            },
            onStart: (slot, code) => {
                const snapshot = this.snapshot;
                if (!snapshot?.stage || !snapshot.setup) throw new Error('合作关配置缺失');
                this.session = new CoopCampaign(chapterFromStage(snapshot.stage), snapshot.setup, Number.parseInt(code.slice(0, 8), 16));
                this.lobby.active = false;
                this.waitingPage.active = false;
                this.battlefield.root.active = true;
                this.battlefield.startCoop(this.session, slot);
            },
            onFrame: ({ inputs }) => {
                this.session?.step(inputs);
                const phase = this.session?.battle.phase;
                if (phase === 'won' || phase === 'lost') this.connection.close(true);
            },
            onEnd: reason => {
                if (reason === 'incorrect_password' && this.passwordRoom) {
                    this.setBusy(false);
                    this.status.string = '';
                    this.passwordStatus.string = '密码错误，请重试';
                    return;
                }
                this.returnToLobby(errors[reason] ?? reason);
            },
        });
    }

    layout(height: number): void {
        const screenHeight = Math.max(campHeight, height);
        const extra = screenHeight - campHeight;
        const inset = extra / 2;
        const backgroundScale = screenHeight / campHeight;
        for (const background of [this.lobbyBackground, this.waitingBackground, this.passwordShade]) {
            background.setScale(1, backgroundScale, 1);
        }
        this.lobbyTop.setPosition(0, inset);
        this.waitingTop.setPosition(0, inset);
        this.waitingBottom.setPosition(0, -inset);
        this.status.node.setPosition(0, -319 - inset);
        this.createForm.setPosition(0, -extra);
        for (const page of [this.joinPage, this.createPage]) {
            page.setPosition(0, -106 + inset);
            const graphics = page.getComponent(Graphics)!;
            graphics.clear();
            rect(graphics, -192, -180 - extra, 384, 360 + extra, paper, 13);
        }
        this.layoutList(this.roomList, -8 - inset, roomListHeight + extra, this.rooms.length);
        this.layoutList(this.stageList, 42 - inset, stageListHeight + extra, this.chapters.length);
        this.roomNotice.node.setPosition(0, 16 - inset);
        this.stageNotice.node.setPosition(0, 42 - inset);
        this.battlefield.layout(screenHeight);
    }

    private layoutList(list: ReturnType<typeof verticalList>, y: number, height: number, rows: number): void {
        const viewport = list.scroll.node;
        const size = viewport.getComponent(UITransform)!;
        if (size.height === height) return;
        viewport.setPosition(0, y);
        size.height = height;
        this.resetListScroll(list, rows);
    }

    open(): void {
        this.close();
        this.lobby.active = true;
        this.showTab(0);
        this.status.string = '';
        this.rooms = [];
        this.chapters = [];
        this.selectedStage = undefined;
        this.roomNotice.string = '正在读取房间…';
        this.stageNotice.string = '正在读取合作关卡…';
        this.renderRooms();
        this.renderStages();
        this.setBusy(false);
        void this.loadRooms();
        void this.loadStages();
    }

    close(graceful = false): void {
        this.generation++;
        this.connection.close(graceful);
        this.availableUrls = [];
        this.loadingRooms = false;
        this.loadingStages = false;
        this.lobby.active = false;
        this.waitingPage.active = false;
        this.createPassword.string = '';
        this.hidePasswordDialog();
        this.session = undefined;
        this.snapshot = undefined;
        this.entry = undefined;
        this.battlefield.reset();
        this.battlefield.root.active = false;
    }

    update(dt: number): void {
        if (this.session) {
            this.battlefield.update(dt);
        } else if (this.lobby.activeInHierarchy && !this.busy && !this.passwordRoom) {
            this.refreshIn -= dt;
            if (this.refreshIn <= 0) void this.loadRooms();
        }
    }

    private returnToLobby(message = '', graceful = false): void {
        const reloadStages = this.loadingStages;
        this.close(graceful);
        this.lobby.active = true;
        this.showTab(0);
        this.setBusy(false);
        this.status.string = message;
        void this.loadRooms();
        if (reloadStages) void this.loadStages();
    }

    private setBusy(busy: boolean): void {
        this.busy = busy;
        this.roomRefresh.control.interactable = !busy && !this.loadingRooms;
        this.stageRefresh.control.interactable = !busy && !this.loadingStages;
        this.passwordJoin.control.interactable = !busy;
        this.createRoom.control.interactable = !busy && this.availableUrls.length > 0 && !!this.selectedStage;
        for (const tab of this.tabs) tab.control.interactable = !busy;
        for (const row of this.stageRows) row.control.interactable = !busy;
        for (const join of this.joinButtons) join.control.interactable = !busy;
    }

    private showTab(index: number): void {
        this.joinPage.active = index === 0;
        this.createPage.active = index === 1;
        this.tabs.forEach(({ control, text }, tabIndex) => {
            const selected = tabIndex === index;
            const graphics = control.node.getComponent(Graphics)!;
            graphics.clear();
            rect(graphics, -90, -19, 180, 38, selected ? gold : purple, 8);
            text.color = selected ? ink : cream;
        });
    }

    private showWaiting(full: boolean): void {
        const entry = this.entry;
        if (!entry?.code) return;
        this.waitingStage.string = entry.stageName;
        this.waitingCode.string = `房间 ${roomNumber(entry.code)} · ${entry.locked ? '需密码' : '公开'}`;
        this.waitingCount.string = full ? '2 / 2 人' : '1 / 2 人';
        this.waitingRole.string = entry.host ? '你 · 房主' : '你';
        this.waitingPeer.string = full ? '已入队' : '等待加入';
        this.waitingPeerIcon.string = full ? '✓' : '＋';
        this.waitingPeerIcon.color = full ? gold : muted;
        this.waitingStatus.string = full ? '队伍已满，正在准备开战…' : '等待队友加入';
        this.lobby.active = false;
        this.waitingPage.active = true;
    }

    private async loadRooms(): Promise<void> {
        if (this.busy || this.loadingRooms) return;
        const generation = this.generation;
        this.loadingRooms = true;
        this.refreshIn = refreshInterval;
        this.setBusy(this.busy);
        try {
            const endpoints = await this.actions.endpoints();
            if (generation !== this.generation) return;
            const discovery = await listDiscoveredRooms(endpoints);
            if (generation !== this.generation) return;
            this.availableUrls = discovery.urls;
            const rooms = discovery.rooms.filter(room => coopSelection(room.selection));
            this.roomNotice.string = '当前没有可加入的房间';
            if (rooms.length !== this.rooms.length || rooms.some((room, index) => {
                const previous = this.rooms[index];
                return room.url !== previous.url || room.code !== previous.code || room.selection !== previous.selection ||
                    room.requiresPassword !== previous.requiresPassword;
            })) {
                this.rooms = rooms;
                this.renderRooms();
            }
        } catch (error) {
            if (generation !== this.generation) return;
            this.roomNotice.string = error instanceof Error ? error.message : '房间列表读取失败，请刷新重试';
            this.availableUrls = [];
            this.rooms = [];
            this.renderRooms();
        } finally {
            if (generation === this.generation) {
                this.loadingRooms = false;
                this.refreshIn = refreshInterval;
                this.setBusy(this.busy);
            }
        }
    }

    private async loadStages(): Promise<void> {
        if (this.busy || this.loadingStages) return;
        const generation = this.generation;
        this.loadingStages = true;
        this.setBusy(this.busy);
        this.stageNotice.string = '正在读取合作关卡…';
        try {
            const chapters = await this.actions.list();
            if (generation !== this.generation) return;
            this.chapters = chapters;
            this.stageNotice.string = '当前没有开放的合作关卡';
            this.renderStages();
            this.renderRooms();
        } catch (error) {
            if (generation === this.generation) this.stageNotice.string = error instanceof Error ? error.message : '读取关卡失败';
        } finally {
            if (generation === this.generation) {
                this.loadingStages = false;
                this.setBusy(this.busy);
            }
        }
    }

    private resetList(list: ReturnType<typeof verticalList>, rows: number): void {
        for (const row of [...list.content.children]) {
            row.removeFromParent();
            row.destroy();
        }
        this.resetListScroll(list, rows);
    }

    private resetListScroll(list: ReturnType<typeof verticalList>, rows: number): void {
        const { size, scroll } = list;
        scroll.stopAutoScroll();
        size.height = Math.max(scroll.node.getComponent(UITransform)!.height, rows * rowPitch);
        scroll.scrollToTop();
    }

    private renderRooms(): void {
        this.resetList(this.roomList, this.rooms.length);
        this.roomNotice.node.active = this.rooms.length === 0;
        this.joinButtons = this.rooms.map((room, index) => {
            const row = card(this.roomList.content, 0, -34 - index * rowPitch, 354, 68, paperBorder, 10);
            card(row, 0, 0, 352, 66, cream, 9);
            leftLabel(row, this.roomStageName(room), -46, 12, 236, 19, ink, true);
            const access = room.requiresPassword ? '需密码' : '公开';
            leftLabel(row, `${roomNumber(room.code)} · 1/2 人 · ${access}`, -46, -13, 236, 14, inkMuted);
            return button(row, '加入', 126, 0, 76, 40, () => {
                if (this.busy) return;
                if (!room.requiresPassword) {
                    this.join(room);
                    return;
                }
                this.passwordRoom = room;
                this.passwordTitle.string = `加入房间 ${roomNumber(room.code)}`;
                this.passwordStatus.string = '';
                this.passwordDialog.active = true;
            }, gold);
        });
        this.setBusy(this.busy);
    }

    private renderStages(): void {
        this.resetList(this.stageList, this.chapters.length);
        this.stageNotice.node.active = this.chapters.length === 0;
        const selected = this.chapters.find(chapter => chapter.id === this.selectedStage?.id) ?? this.chapters[0];
        this.stageRows = this.chapters.map((chapter, index) => {
            const { control, text } = button(this.stageList.content, chapter.name, 0, -34 - index * rowPitch, 354, 68,
                () => this.selectStage(chapter), paperBorder);
            text.node.active = false;
            const row = control.node;
            card(row, 0, 0, 350, 64, cream, 8);
            card(row, -134, 0, 66, 49, paper, 6);
            illustration(row, 'camp/camp-map', -134, 0, 64, 47);
            leftLabel(row, chapter.name, 7, 12, 198, 19, ink, true);
            leftLabel(row, `${chapter.duration} 秒怪潮 · 首领战`, 7, -13, 198, 14, inkMuted);
            const mark = label(row, '✓', 145, 0, 36, 20, ink, true);
            return { control, mark, chapter };
        });
        this.selectStage(selected);
    }

    private selectStage(chapter?: Chapter): void {
        this.selectedStage = chapter;
        for (const row of this.stageRows) {
            const selected = row.chapter === chapter;
            row.mark.node.active = selected;
            const graphics = row.control.node.getComponent(Graphics)!;
            graphics.clear();
            rect(graphics, -177, -34, 354, 68, selected ? new Color('#9D7650') : paperBorder, 9);
        }
        this.setBusy(this.busy);
    }

    private roomStageName(room: DiscoveredRoom): string {
        const stageId = coopSelection(room.selection)?.stageId;
        return this.chapters.find(chapter => chapter.id === stageId)?.name ?? `关卡 ${stageId}`;
    }

    private hidePasswordDialog(): void {
        this.passwordRoom = undefined;
        this.joinPassword.string = '';
        this.passwordDialog.active = false;
    }

    private join(room: DiscoveredRoom, password?: string): void {
        this.entry = { code: room.code, stageName: this.roomStageName(room), locked: room.requiresPassword, host: false };
        this.setBusy(true);
        this.status.string = '正在加入房间…';
        this.connection.connect(room.url, { type: 'join', code: room.code, password });
    }

    private async create(chapter: Chapter): Promise<void> {
        if (this.busy) return;
        const generation = this.generation;
        const password = this.createPassword.string || undefined;
        this.setBusy(true);
        this.status.string = '正在准备开战配置…';
        try {
            const snapshot = await this.actions.setup(chapter.id);
            if (generation !== this.generation) return;
            const url = this.availableUrls[Math.floor(Math.random() * this.availableUrls.length)];
            if (!url) throw new Error('当前没有可用的帧同步服务');
            this.entry = { stageName: chapter.name, locked: !!password, host: true };
            this.snapshot = snapshot;
            this.connection.connect(url, { type: 'create', selection: `coop-v3:${chapter.id}:${snapshot.configVersion}`, password });
        } catch (error) {
            if (generation !== this.generation) return;
            this.setBusy(false);
            this.status.string = error instanceof Error ? error.message : '创建房间失败';
        }
    }
}
