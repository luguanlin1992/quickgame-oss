import { initGameAudio, playSound, soundLabel, toggleGameAudio } from './game-audio';
import { _decorator, Button, Color, Component, Director, director, EditBox, Graphics, Label, Node, resources, Sprite, SpriteFrame, UITransform, sys } from 'cc';
import type { Scene } from 'cc';
import { PREVIEW } from 'cc/env';
import { backpackGM } from './backpack-gm';
import type { Chapter } from './campaign-battle';
import { chapterFromStage } from './campaign-battle';
import { CampaignView } from './campaign-view';
import { challengeBattle } from './campaign-challenge';
import { AllocateTalentRequestSchema, AllocateTalentResponseSchema, GetTalentsRequestSchema, GetTalentsResponseSchema, TalentResult } from './generated/talent_pb';
import type { TalentState } from './generated/talent_pb';
import {
    CampaignResult, ClearCampaignStageRequestSchema, ClearCampaignStageResponseSchema,
    GetCampaignProgressRequestSchema, GetCampaignProgressResponseSchema,
    StartCampaignBattleRequestSchema, StartCampaignBattleResponseSchema,
} from './generated/campaign_pb';
import type { ClearCampaignStageRequest, StartCampaignBattleResponse } from './generated/campaign_pb';
import {
    CampView, campHeight, campWidth, card, label, lobbyBackground, lobbyGold,
    lobbyOutline, lobbyPurple, lobbyText, lobbyWhite, node, rect,
} from './camp-view';
import type { CampScreen } from './camp-view';
import { CoopCampaignView } from './coop-campaign-view';
import { requestFrameSyncUrls } from './frame-sync';
import { GameSocket } from './game-socket';
import { GameResponseError } from './game-wire';
import './ios-graphics';
import { useIOSInlineInput } from './ios-inline-input';
import { GMClient } from './gm-client';
import type { GMAction, GMModule, GMOperation } from './gm-client';
import {
    AccountResult, CreateRoleRequestSchema, CreateRoleResponseSchema,
    PasswordLoginRequestSchema, PasswordLoginResponseSchema, QuickLoginRequestSchema, QuickLoginResponseSchema,
} from './generated/account_pb';
import {
    BackpackResult, ChangeEquipmentRequestSchema, ChangeEquipmentResponseSchema, ExpandBackpackRequestSchema, ExpandBackpackResponseSchema,
    GetBackpackRequestSchema, GetBackpackResponseSchema, GrowEquipmentRequestSchema, GrowEquipmentResponseSchema, EquipmentGrowthAction,
    MoveBackpackSlotRequestSchema, MoveBackpackSlotResponseSchema,
    OrganizeBackpackRequestSchema, OrganizeBackpackResponseSchema,
} from './generated/backpack_pb';
import type { BackpackState, EquippedItem, ExpandBackpackRequest, GrowEquipmentRequest } from './generated/backpack_pb';
import {
    CommandAllocateTalent, CommandGetTalents, CommandClearCampaignStage, CommandGetCampaignProgress, CommandCreateRole, CommandExpandBackpack, CommandGetBackpack, CommandMoveBackpackSlot,
    CommandChangeEquipment, CommandGrowEquipment, CommandOrganizeBackpack, CommandPasswordLogin, CommandPing, CommandQuickLogin, CommandStartCampaignBattle,
} from './generated/commands';
import { PingRequestSchema, PingResponseSchema } from './generated/ping_pb';

const { ccclass, property } = _decorator;
const formWidth = 356;
const fieldWidth = 312;
const fieldHeight = 50;
const muted = new Color('#706176');
const alert = new Color('#943D25');
const formPaper = new Color('#F6EFDB');
const fieldBorder = new Color('#D6CBB1');
const goldShade = new Color('#C77323');
const disabledFill = new Color('#E2D5BD');
const buttonShine = new Color('#FFF18A');
const retryMaxSeconds = 10;
const operationConflictCode = 13;

type StageClear = Pick<ClearCampaignStageRequest, 'stageId' | 'operationId'> & { runId?: string };
type AccountButton = { control: Button; text: Label; face: Graphics };

const talentErrors: Partial<Record<TalentResult, string>> = {
    [TalentResult.NO_POINTS]: '天赋点不足',
    [TalentResult.MAX_RANK]: '该天赋已满级',
    [TalentResult.INVALID]: '该天赋未开放',
    [TalentResult.LOGIN_REQUIRED]: '请重新登录后查看天赋',
    [TalentResult.ROLE_REQUIRED]: '请先创建角色',
};

const campaignErrors: Partial<Record<CampaignResult, string>> = {
    [CampaignResult.LOGIN_REQUIRED]: '请重新登录后同步主线进度',
    [CampaignResult.ROLE_REQUIRED]: '请先创建角色',
    [CampaignResult.INVALID_STAGE]: '该关卡未开放',
    [CampaignResult.LOCKED_STAGE]: '请先通关前置关卡',
    [CampaignResult.INVALID_RUN]: '战斗凭证已失效，请重新开战',
    [CampaignResult.RUN_NOT_READY]: '结算尚未开放，请稍后刷新主线',
    [CampaignResult.CHALLENGE_LOCKED]: '首通该章节后解锁高难挑战',
    [CampaignResult.BACKPACK_FULL]: '背包空间不足，腾出空间后返回主线结算',
};

type Expansion = Pick<ExpandBackpackRequest, 'operationId' | 'expectedLevel'>;
type GrowthOperation = Pick<GrowEquipmentRequest, 'operationId' | 'action' | 'target'>;

const backpackErrors: Partial<Record<BackpackResult, string>> = {
    [BackpackResult.LOGIN_REQUIRED]: '请先登录',
    [BackpackResult.ROLE_REQUIRED]: '请先创建角色',
    [BackpackResult.MAX_LEVEL]: '背包已达扩容上限',
    [BackpackResult.INSUFFICIENT_ITEMS]: '扩容材料不足',
    [BackpackResult.LEVEL_CHANGED]: '背包等级已变化，请查看最新扩容条件',
    [BackpackResult.INVALID_SLOT]: '无效的背包格子',
    [BackpackResult.SLOT_CHANGED]: '格子内容已变化，请重新选择',
    [BackpackResult.NOT_EQUIPMENT]: '这件道具无法装备到该部位',
    [BackpackResult.EQUIPMENT_CHANGED]: '穿戴状态已变化，请重新操作',
    [BackpackResult.FULL]: '背包空间不足，无法卸下装备',
};

function newOperationId(): string {
    const random = new Uint8Array(16);
    if (globalThis.crypto?.getRandomValues) {
        globalThis.crypto.getRandomValues(random);
    } else {
        const nativeOperationId = (globalThis as typeof globalThis & {
            quickGameNativeOperationId?: () => string;
        }).quickGameNativeOperationId;
        if (nativeOperationId) return nativeOperationId();
        if (!PREVIEW) throw new Error('当前环境无法生成操作编号');
        // Creator 自带模拟器缺少 Web Crypto，操作编号仅用于本地预览的请求去重。
        for (let i = 0; i < random.length; i++) random[i] = Math.floor(Math.random() * 256);
    }
    return Array.from(random, (byte) => byte.toString(16).padStart(2, '0')).join('');
}

const accountErrors: Partial<Record<AccountResult, string>> = {
    [AccountResult.INVALID_USERNAME]: '用户名须为 1 至 32 个字符',
    [AccountResult.INVALID_PASSWORD]: '请输入密码，长度不超过 72 字节',
    [AccountResult.WRONG_PASSWORD]: '密码错误，请重试',
    [AccountResult.LOGIN_REQUIRED]: '请先登录',
    [AccountResult.INVALID_ROLE_NAME]: '角色名须为 1 至 24 个字符',
    [AccountResult.ALREADY_LOGGED_IN]: '当前连接已经登录',
};

// 与 Go strings.TrimSpace 使用相同的字符集，兼容原生 V8。
const accountWhitespace = '\t-\r \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000';
const accountTrim = new RegExp(`^[${accountWhitespace}]+|[${accountWhitespace}]+$`, 'g');
const useFullScreenLogin = sys.isNative && sys.os === sys.OS.IOS;
const isNativeBuild = !PREVIEW && sys.isNative;

@ccclass('AccountPanel')
export class AccountPanel extends Component {
    @property({ tooltip: 'Go 服务端的 WebSocket 地址' })
    serverUrl = 'ws://127.0.0.1:8080/ws';

    private panel!: Node;
    private loginBackground!: Node;
    private form!: Node;
    private modeTrack!: Node;
    private title!: Label;
    private message!: Label;
    private connectionStatus!: Label;
    private role = '';
    private camp!: CampView;
    private campaign!: CampaignView;
    private coop!: CoopCampaignView;
    private campaignOwner?: string;
    private campaignRunId?: string;
    private campaignReturnScreen: 'home' | 'challenge' = 'home';
    private talents?: TalentState;
    private highestCleared?: number;
    private campaignStages: readonly Chapter[] = [];
    private selectedCampaignStageId?: number;
    private campaignMessage = '';
    private readonly pendingClears = new Map<string, StageClear>();
    private username!: EditBox;
    private password!: EditBox;
    private roleName!: EditBox;
    private soundToggle!: AccountButton;
    private passwordMode!: AccountButton;
    private quickMode!: AccountButton;
    private submit!: AccountButton;
    private logout!: AccountButton;
    private backpack: BackpackState | undefined;
    private equipment: EquippedItem[] = [];
    private selectedSlot: number | undefined;
    private selectedEquipmentSlot: string | undefined;
    private accountKey: string | undefined;
    private readonly pendingGrowth = new Map<string, GrowthOperation>();
    private readonly pendingExpansions = new Map<string, Expansion>();
    private readonly gm = new GMClient();
    private connection: GameSocket | null = null;
    private connected = false;
    private retryDelay = 1;
    private busy = false;
    private usePassword = true;
    // 未收到业务响应时保留操作 ID，重试同一名字会重放原结果。
    private pendingRole: { name: string; operationId: string } | null = null;
    private screen: CampScreen | 'login' | 'create' | 'campaign' | 'coop' = 'login';

    protected onLoad(): void {
        initGameAudio(this.node);
        this.panel = node(this.node, '账号面板', 0, 0, campWidth, campHeight);
        this.loginBackground = node(this.panel, '登录背景', 0, 0, campWidth, campHeight);
        lobbyBackground(this.loginBackground, useFullScreenLogin);
        this.soundToggle = this.makeButton(soundLabel(), 140, 342, 104, 32, () => {
            toggleGameAudio();
            this.soundToggle.text.string = soundLabel();
        }, this.panel, false);
        this.paintButton(this.soundToggle, lobbyPurple);
        this.title = lobbyText(this.panel, '', 0, 300, formWidth, 42);
        const art = node(this.panel, '营地插画', 0, 177, 315, 210);
        const sprite = art.addComponent(Sprite);
        sprite.sizeMode = Sprite.SizeMode.CUSTOM;
        resources.load('camp/camp-map/spriteFrame', SpriteFrame, (error, frame) => {
            if (!error && art.isValid) sprite.spriteFrame = frame;
        });

        const frame = card(this.panel, 0, -112, formWidth + 8, 352, lobbyOutline, 20);
        this.form = card(frame, 0, 3, formWidth, 338, formPaper, 16);
        this.modeTrack = card(this.form, 0, 128, fieldWidth, 46, lobbyOutline, 10);
        this.passwordMode = this.makeButton('密码登录', -77, 128, 150, 38, () => this.changeMode(true));
        this.quickMode = this.makeButton('快捷登录', 77, 128, 150, 38, () => this.changeMode(false));
        this.username = this.makeInput('用户名', 68);
        this.password = this.makeInput('密码', 6, true);
        this.roleName = this.makeInput('角色名', 40);
        this.submit = this.makeButton('进入营地', 0, -64, fieldWidth, 54, this.onSubmit);
        this.message = label(this.form, '', 0, -111, fieldWidth, 17, alert, true);
        this.logout = this.makeButton('返回登录', 0, -143, 132, 34, this.returnToLogin);
        this.paintButton(this.logout, lobbyPurple);
        const status = card(this.panel, 0, -318, formWidth, 34, lobbyPurple, 10);
        this.connectionStatus = label(status, '', 0, 0, formWidth - 16, 15, lobbyWhite);
        this.camp = new CampView(this.node, {
            home: this.showHome,
            campaign: this.launchCampaign,
            switchCampaignStage: this.switchCampaignStage,
            coop: this.openCoop,
            challenge: this.launchChallenge,
            refreshCampaign: this.syncCampaign,
            talent: this.allocateTalent,
            reloadTalents: this.loadTalents,
            backpack: this.openBackpack,
            section: (screen) => {
                if (this.busy) return;
                this.screen = screen;
                this.message.string = '';
                this.refresh();
                if (screen === 'evolution') void this.loadTalents();
                if (screen === 'challenge' && this.highestCleared === undefined) void this.syncCampaign();
            },
            logout: this.returnToLogin,
            refresh: this.loadBackpack,
            select: (slot) => {
                this.selectedSlot = slot;
                this.selectedEquipmentSlot = undefined;
                this.message.string = '';
                this.refreshCamp();
            },
            selectEquipped: (slot) => {
                this.selectedEquipmentSlot = slot;
                this.selectedSlot = undefined;
                this.message.string = '';
                this.refreshCamp();
            },
            move: (from, to) => this.rearrangeBackpack({ from, to }),
            organize: () => this.rearrangeBackpack(),
            expand: this.onBackpackAction,
            equip: () => this.changeEquipment(),
            unequip: () => this.changeEquipment(this.selectedEquipmentSlot),
            upgrade: () => this.growEquipment(EquipmentGrowthAction.UPGRADE),
            merge: () => this.growEquipment(EquipmentGrowthAction.MERGE),
            gm: this.openGM,
            retryGM: () => this.runGM(),
            executeGM: this.executeGM,
        }, [backpackGM]);
        this.campaign = new CampaignView(this.node, {
            start: this.startCampaignStage,
            leave: this.leaveCampaignStage,
            clear: this.finishCampaignStage,
        });
        this.coop = new CoopCampaignView(this.node, {
            home: this.showHome,
            endpoints: this.listCoopEndpoints,
            list: this.listCoopStages,
            setup: this.loadCoopSetup,
        });
        this.layout();
    }

    protected onEnable(): void {
        this.node.on(Node.EventType.SIZE_CHANGED, this.layout, this);
        this.returnToLogin();
    }

    protected update(dt: number): void {
        this.camp.update(dt);
        this.campaign.update(dt);
        this.coop.update(dt);
    }

    protected onDisable(): void {
        this.coop.close();
        this.campaign.reset();
        this.campaignOwner = undefined;
        this.campaignRunId = undefined;
        this.node.off(Node.EventType.SIZE_CHANGED, this.layout, this);
        this.unschedule(this.connect);
        this.closeConnection();
        this.password.string = '';
    }

    private readonly layout = (): void => {
        const { width, height } = this.node.getComponent(UITransform)!.contentSize;
        const campScale = Math.max(0.1, Math.min(width * 0.96 / campWidth, height * 0.97 / campHeight));
        this.panel.setScale(campScale, campScale, 1);
        if (useFullScreenLogin) {
            this.loginBackground.setScale(width / (campWidth * campScale), height / (campHeight * campScale), 1);
        }
        const campLayoutHeight = height * 0.97 / campScale;
        this.camp.root.setScale(campScale, campScale, 1);
        this.camp.layout(campLayoutHeight);
        this.campaign.root.setScale(campScale, campScale, 1);
        this.campaign.layout(campLayoutHeight);
        this.coop.root.setScale(campScale, campScale, 1);
        this.coop.layout(campLayoutHeight);
    };

    private readonly returnToLogin = (): void => {
        this.coop.close();
        this.unschedule(this.connect);
        this.closeConnection();
        this.retryDelay = 1;
        this.screen = 'login';
        this.password.string = '';
        this.roleName.string = '';
        this.message.string = '';
        this.connect();
    };

    private readonly connect = (): void => {
        this.connectionStatus.string = '正在连接…';
        this.refresh();
        const connection = new GameSocket(() => {
            this.connected = true;
            this.connectionStatus.string = '已连接';
            this.refresh();
            void this.sendPing();
            this.schedule(this.sendPing, 5);
        }, (message, retryable) => {
            this.closeConnection();
            this.message.string = '';
            this.connectionStatus.string = message;
            if (retryable) {
                this.connectionStatus.string = `${message} · ${this.retryDelay} 秒后自动重试`;
                this.scheduleOnce(this.connect, this.retryDelay);
                this.retryDelay = Math.min(this.retryDelay * 2, retryMaxSeconds);
            }
            if (this.screen === 'coop') return;
            if (this.campaign.inBattle) {
                if (this.campaignOwner && this.readClear(this.campaignOwner)) {
                    this.campaign.settlement('通关待同步，重新登录后进入主线');
                }
                this.campaignMessage = '已断线 · 返回后请重新登录';
                this.refresh();
                return;
            }
            this.screen = 'login';
            this.refresh();
        });
        this.connection = connection;
        connection.connect(this.serverUrl);
    };

    private closeConnection(): void {
        this.unschedule(this.sendPing);
        this.connection?.close();
        this.connection = null;
        this.accountKey = undefined;
        this.backpack = undefined;
        this.equipment = [];
        this.connected = false;
        this.busy = false;
    }

    private readonly sendPing = async (): Promise<void> => {
        const connection = this.connection;
        if (!connection) {
            return;
        }
        const started = performance.now();
        try {
            await connection.request(CommandPing, PingRequestSchema, {}, PingResponseSchema);
            if (this.connection === connection) {
                this.retryDelay = 1;
                const elapsed = Math.round(performance.now() - started);
                this.connectionStatus.string = `已连接 · Ping ${elapsed} ms`;
            }
        } catch (error) {
            if (this.connection === connection) {
                this.connectionStatus.string = error instanceof Error ? error.message : '心跳失败';
            }
        }
    };

    private changeMode(usePassword: boolean): void {
        this.usePassword = usePassword;
        this.password.string = '';
        this.message.string = '';
        this.refresh();
    }

    private readonly onSubmit = async (): Promise<void> => {
        const connection = this.connection;
        if (!connection || !this.connected || this.busy || (this.screen !== 'login' && this.screen !== 'create')) {
            return;
        }
        this.busy = true;
        this.message.string = '';
        this.refresh();
        try {
            if (this.screen === 'login') {
                const username = this.username.string;
                const response = this.usePassword
                    ? await connection.request(CommandPasswordLogin, PasswordLoginRequestSchema,
                        { username, password: this.password.string }, PasswordLoginResponseSchema)
                    : await connection.request(CommandQuickLogin, QuickLoginRequestSchema, { username }, QuickLoginResponseSchema);
                if (this.connection !== connection) {
                    return;
                }
                if (response.result !== AccountResult.OK) {
                    this.showError(response.result);
                    return;
                }
                const canonicalUsername = username.replace(accountTrim, '');
                this.accountKey = JSON.stringify([this.usePassword, canonicalUsername]);
                this.password.string = '';
                if (response.roleName) {
                    this.showRole(response.roleName);
                } else {
                    this.screen = 'create';
                }
            } else {
                const name = this.roleName.string.trim();
                if (this.pendingRole?.name !== name) {
                    this.pendingRole = { name, operationId: newOperationId() };
                }
                const response = await connection.request(CommandCreateRole, CreateRoleRequestSchema,
                    this.pendingRole, CreateRoleResponseSchema);
                if (this.connection !== connection) {
                    return;
                }
                this.pendingRole = null;
                if (response.result === AccountResult.OK || response.result === AccountResult.ROLE_EXISTS) {
                    this.showRole(response.roleName);
                } else {
                    this.showError(response.result);
                }
            }
        } catch (error) {
            if (this.connection === connection) {
                this.message.string = error instanceof Error ? error.message : '请求失败';
            }
        } finally {
            if (this.connection === connection) {
                this.busy = false;
                this.refresh();
                void this.syncCampaign();
            }
        }
    };

    private showError(result: AccountResult): void {
        this.message.string = accountErrors[result] ?? '请求失败';
    }

    private showRole(name: string): void {
        this.screen = 'home';
        this.role = name;
        this.campaignStages = [];
        this.talents = undefined;
        this.highestCleared = undefined;
        this.selectedCampaignStageId = undefined;
        this.campaignMessage = '';
    }

    private refresh(): void {
        const login = this.screen === 'login';
        const createRole = this.screen === 'create';
        this.panel.active = login || createRole;
        this.campaign.root.active = this.screen === 'campaign';
        this.coop.root.active = this.screen === 'coop';
        this.camp.root.active = !this.panel.active && !this.campaign.root.active && !this.coop.root.active;
        this.title.string = createRole ? '创建角色' : '营地登录';
        this.username.node.active = login;
        this.username.node.setPosition(0, this.usePassword ? 68 : 38);
        this.password.node.active = login && this.usePassword;
        this.roleName.node.active = createRole;
        this.username.tabIndex = login ? 0 : -1;
        this.password.tabIndex = login && this.usePassword ? 1 : -1;
        this.roleName.tabIndex = createRole ? 0 : -1;
        this.modeTrack.active = login;
        this.passwordMode.control.node.active = this.quickMode.control.node.active = login;
        this.passwordMode.control.interactable = !this.usePassword && !this.busy;
        this.quickMode.control.interactable = this.usePassword && !this.busy;
        this.paintButton(this.passwordMode, this.usePassword ? lobbyGold : lobbyPurple);
        this.paintButton(this.quickMode, this.usePassword ? lobbyPurple : lobbyGold);
        this.submit.control.interactable = this.connected && !this.busy;
        this.paintButton(this.submit, this.submit.control.interactable ? lobbyGold : disabledFill, true);
        this.submit.text.string = this.busy ? '请稍候…' : createRole ? '创建角色' : '进入营地';
        this.logout.control.node.active = createRole;
        this.logout.control.interactable = !this.busy;
        this.refreshCamp();
    }

    private get viewingBackpack(): boolean {
        return this.screen === 'backpack' || this.screen === 'expand';
    }

    private materials(): { id: number; required: number; owned: number }[] {
        const owned = new Map<number, number>();
        for (const slot of this.backpack?.slots ?? []) {
            owned.set(slot.itemId, (owned.get(slot.itemId) ?? 0) + slot.quantity);
        }
        return Object.entries(this.backpack?.nextExpansion?.costs ?? {}).map(([key, required]) => {
            const id = Number(key);
            return { id, required, owned: owned.get(id) ?? 0 };
        });
    }

    private refreshCamp(): void {
        if (this.screen === 'campaign') {
            this.campaign.renderStatus(this.busy, this.campaignMessage);
            return;
        }
        if (this.screen === 'login' || this.screen === 'create' || this.screen === 'coop') {
            return;
        }

        const chapter = this.selectedCampaignStage;
        this.camp.render({
            screen: this.screen,
            roleName: this.role,
            backpack: this.backpack,
            equipment: this.equipment,
            materials: this.screen === 'expand' ? this.materials() : [],
            selectedSlot: this.selectedSlot,
            selectedEquipmentSlot: this.selectedEquipmentSlot,
            busy: this.busy,
            message: this.message.string,
            gmPending: this.gm.hasPending(this.accountKey),
            chapter,
            chapterIndex: this.campaignStages.findIndex(stage => stage === chapter),
            chapterCount: this.campaignStages.length,
            chapterCleared: !!chapter && this.highestCleared !== undefined && chapter.id <= this.highestCleared,
            chapterUnlocked: !!chapter && this.isCampaignStageUnlocked(chapter),
            campaignReady: this.highestCleared !== undefined,
            challenges: this.challengeStages,
            talents: this.talents,
            campaignMessage: this.campaignMessage,
        });
    }

    private readonly showHome = (): void => {
        if (this.screen === 'campaign' && this.busy) return;
        if (this.screen === 'coop') {
            this.coop.close(true);
            if (!this.accountKey) {
                this.screen = 'login';
                this.refresh();
                return;
            }
        }
        this.screen = 'home';
        this.message.string = '';
        this.refresh();
    };

    private readonly openCoop = (): void => {
        if (this.screen !== 'home' || this.busy) return;
        this.screen = 'coop';
        this.refresh();
        this.coop.open();
    };

    private readonly listCoopEndpoints = async (): Promise<string[]> => {
        const connection = this.connection;
        if (!this.accountKey || !connection) throw new Error('请返回登录后再进入合作');
        return requestFrameSyncUrls(connection, isNativeBuild);
    };

    private readonly listCoopStages = async (): Promise<readonly Chapter[]> => {
        const connection = this.connection;
        if (!this.accountKey || !connection) throw new Error('请返回登录后再进入合作');
        const response = await connection.request(CommandGetCampaignProgress,
            GetCampaignProgressRequestSchema, {}, GetCampaignProgressResponseSchema);
        if (response.result !== CampaignResult.OK) throw new Error(campaignErrors[response.result] ?? '读取合作关卡失败');
        return response.stages.filter(stage => stage.mapType === 'coop').map(chapterFromStage);
    };

    private readonly loadCoopSetup = async (stageId: number): Promise<StartCampaignBattleResponse> => {
        const connection = this.connection;
        if (!this.accountKey || !connection) throw new Error('请返回登录后再开始合作');
        const response = await connection.request(CommandStartCampaignBattle,
            StartCampaignBattleRequestSchema, { stageId, operationId: newOperationId() }, StartCampaignBattleResponseSchema);
        if (response.result !== CampaignResult.OK || response.stage?.mapType !== 'coop' || !response.setup || !response.configVersion) {
            throw new Error(campaignErrors[response.result] ?? '无法读取合作开战配置');
        }
        return response;
    };

    private get nextCampaignStage(): Chapter | undefined {
        const highest = this.highestCleared;
        return highest === undefined ? undefined : this.campaignStages.find(stage => stage.id > highest);
    }

    private get selectedCampaignStage(): Chapter | undefined {
        return this.campaignStages.find(stage => stage.id === this.selectedCampaignStageId) ??
            this.nextCampaignStage ?? this.campaignStages[this.campaignStages.length - 1];
    }

    private isCampaignStageUnlocked(chapter: Chapter): boolean {
        return this.highestCleared !== undefined &&
            (chapter.id <= this.highestCleared || chapter.id === this.nextCampaignStage?.id);
    }

    private readonly switchCampaignStage = (direction: -1 | 1): void => {
        if (this.screen !== 'home' || this.busy) return;
        const selected = this.selectedCampaignStage;
        const index = this.campaignStages.findIndex(stage => stage === selected);
        const stage = this.campaignStages[index + direction];
        if (!stage || index < 0) return;
        this.selectedCampaignStageId = stage.id;
        if (this.highestCleared !== undefined) this.campaignMessage = '';
        this.refreshCamp();
    };

    private readonly launchCampaign = (): void => {
        if (this.screen !== 'home' || this.busy) return;
        if (this.highestCleared === undefined) {
            void this.syncCampaign();
        } else if (this.selectedCampaignStage) {
            void this.startCampaignStage(this.selectedCampaignStage);
        }
    };

    private get challengeStages(): readonly Chapter[] {
        return this.campaignStages.filter(stage => stage.id <= (this.highestCleared ?? 0));
    }

    private readonly launchChallenge = (stageId: number): void => {
        const stage = this.challengeStages.find(chapter => chapter.id === stageId);
        if (stage && this.screen === 'challenge') void this.startCampaignStage({ ...stage, challenge: true });
    };

    private readonly loadTalents = (): Promise<void> => this.updateTalents();
    private readonly allocateTalent = (talentId: string): Promise<void> => this.updateTalents(talentId);

    private async updateTalents(talentId?: string): Promise<void> {
        const connection = this.connection;
        if (!connection || this.busy || this.screen !== 'evolution') return;
        this.busy = true;
        this.message.string = '';
        this.refreshCamp();
        try {
            const reply = talentId
                ? await connection.request(CommandAllocateTalent, AllocateTalentRequestSchema,
                    { talentId, operationId: newOperationId() }, AllocateTalentResponseSchema)
                : await connection.request(CommandGetTalents, GetTalentsRequestSchema, {}, GetTalentsResponseSchema);
            if (connection !== this.connection) return;
            this.talents = reply.state;
            this.message.string = reply.result === TalentResult.OK
                ? talentId ? '天赋已点亮' : ''
                : talentErrors[reply.result] ?? '天赋操作失败';
        } catch (error) {
            if (connection === this.connection) {
                // 响应丢失时重新查询实际等级，避免盲目补点。
                this.talents = undefined;
                this.message.string = error instanceof Error ? error.message : '无法读取天赋';
            }
        } finally {
            if (connection === this.connection) {
                this.busy = false;
                this.refreshCamp();
            }
        }
    }

    private get campaignAccount(): string | undefined {
        return this.accountKey === undefined ? undefined : `pj0:campaign:${JSON.stringify([this.serverUrl, this.accountKey])}`;
    }

    private readonly startCampaignStage = async (chapter: Chapter): Promise<void> => {
        const connection = this.connection;
        const owner = this.campaignAccount;
        if (this.busy || (this.screen !== 'home' && this.screen !== 'campaign' && this.screen !== 'challenge')) return;
        if (!connection || !owner) {
            this.campaignMessage = '连接已断开，返回后可重新登录';
            this.refreshCamp();
            return;
        }
        if (!this.isCampaignStageUnlocked(chapter)) return;
        if (this.readClear(owner)) {
            void this.syncCampaign();
            return;
        }
        this.busy = true;
        this.campaignMessage = '正在准备战斗…';
        this.refresh();
        try {
            const reply = await connection.request(CommandStartCampaignBattle,
                StartCampaignBattleRequestSchema,
                { stageId: chapter.id, operationId: newOperationId(), challenge: chapter.challenge ?? false },
                StartCampaignBattleResponseSchema);
            if (connection !== this.connection) return;
            if (reply.result !== CampaignResult.OK) {
                this.campaignMessage = campaignErrors[reply.result] ?? '无法开始战斗';
            } else if (!reply.stage || !reply.setup || !reply.runId || reply.stage.id !== chapter.id) {
                this.campaignMessage = '服务端未下发完整的开战配置';
            } else {
                const stage = chapterFromStage(reply.stage);
                const battle = chapter.challenge ? challengeBattle(stage, reply.setup) : { chapter: stage, setup: reply.setup };
                this.campaign.start(battle.chapter, battle.setup);
                this.campaignOwner = owner;
                this.campaignRunId = reply.runId;
                this.campaignReturnScreen = chapter.challenge ? 'challenge' : 'home';
                this.selectedCampaignStageId = chapter.id;
                this.screen = 'campaign';
                this.campaignMessage = '';
            }
        } catch (error) {
            if (connection === this.connection) this.campaignMessage = error instanceof Error ? error.message : '无法开始战斗';
        } finally {
            if (connection === this.connection) {
                this.busy = false;
                this.refresh();
            }
        }
    };

    private readonly leaveCampaignStage = (): void => {
        if (this.busy) return;
        this.campaign.reset();
        this.campaignOwner = undefined;
        this.campaignRunId = undefined;
        if (!this.accountKey) {
            this.screen = 'login';
            this.refresh();
        } else {
            if (this.highestCleared !== undefined) this.campaignMessage = '';
            this.screen = this.campaignReturnScreen;
            this.message.string = '';
            this.refresh();
        }
    };

    private readonly finishCampaignStage = (chapter: Chapter): void => {
        const owner = this.campaignOwner!;
        this.storeClear(owner, { stageId: chapter.id, operationId: newOperationId(), runId: this.campaignRunId });
        if (this.campaignAccount === owner) {
            void this.syncCampaign();
        } else {
            this.campaign.settlement('通关待同步，重新登录后进入主线');
        }
    };

    private readClear(key: string): StageClear | undefined {
        const inMemory = this.pendingClears.get(key);
        if (inMemory) return inMemory;
        try {
            const stored = sys.localStorage.getItem(key);
            if (!stored) return;
            const value: StageClear | null = JSON.parse(stored);
            if (value && Number.isInteger(value.stageId) && value.stageId > 0 &&
                typeof value.operationId === 'string' && /^[0-9a-f]{32}$/.test(value.operationId) &&
                (value.runId === undefined || (typeof value.runId === 'string' && value.runId.length <= 256))) {
                return value;
            }
        } catch {
            // 存储不可用时，会话内仍可补交。
        }
    }

    private storeClear(key: string, value?: StageClear): void {
        if (value) this.pendingClears.set(key, value);
        else this.pendingClears.delete(key);
        try {
            if (value) sys.localStorage.setItem(key, JSON.stringify(value));
            else sys.localStorage.removeItem(key);
        } catch {
            // 本地存储不可用时保留内存中的待提交记录。
        }
    }

    private readonly syncCampaign = async (): Promise<void> => {
        const connection = this.connection;
        const key = this.campaignAccount;
        if (!connection || !key || this.busy || (this.screen !== 'home' && this.screen !== 'campaign' && this.screen !== 'challenge')) return;
        const previousHighest = this.highestCleared;
        this.busy = true;
        this.campaignMessage = '';
        this.refreshCamp();
        try {
            const pending = this.readClear(key);
            if (pending) {
                const reply = await connection.request(CommandClearCampaignStage,
                    ClearCampaignStageRequestSchema, pending, ClearCampaignStageResponseSchema);
                if (connection !== this.connection) return;
                const saved = reply.result === CampaignResult.OK;
                if (saved || reply.result === CampaignResult.INVALID_STAGE ||
                    reply.result === CampaignResult.LOCKED_STAGE || reply.result === CampaignResult.INVALID_RUN) {
                    this.storeClear(key);
                } else if (reply.result === CampaignResult.BACKPACK_FULL || reply.result === CampaignResult.RUN_NOT_READY) {
                    // 已确认原操作没有入账，保留本场凭证供下次结算。
                    this.storeClear(key, { ...pending, operationId: newOperationId() });
                }
                const rewards = reply.rewards.map(({ name, quantity }) => `${name} ×${quantity}`).join('、');
                this.campaignMessage = saved
                    ? rewards ? `已入背包 · ${rewards}` : ''
                    : campaignErrors[reply.result] ?? '通关同步失败';
                this.campaign.settlement(this.campaignMessage || '通关记录已保存');
                this.highestCleared = saved ? Math.max(this.highestCleared ?? 0, reply.highestCleared) : undefined;
            }
            // 幂等响应可能来自旧请求，选择关卡时以当前服务端进度为准。
            const progress = await connection.request(CommandGetCampaignProgress,
                GetCampaignProgressRequestSchema, {}, GetCampaignProgressResponseSchema);
            if (connection !== this.connection) return;
            if (progress.result !== CampaignResult.OK) {
                this.highestCleared = undefined;
                this.campaignMessage = campaignErrors[progress.result] ?? '读取主线进度失败';
            } else {
                this.campaignStages = progress.stages.filter(stage => !stage.mapType || stage.mapType === 'solo').map(chapterFromStage);
                if (!this.campaignStages.length) {
                    this.highestCleared = undefined;
                    this.campaignMessage = '服务端未下发主线关卡配置';
                } else if (!this.readClear(key)) {
                    this.highestCleared = progress.highestCleared;
                    if (pending && this.selectedCampaignStageId === pending.stageId &&
                        (previousHighest ?? 0) < pending.stageId && pending.stageId <= progress.highestCleared) {
                        this.selectedCampaignStageId = undefined;
                    }
                }
            }
        } catch (error) {
            if (connection !== this.connection) return;
            const pending = this.readClear(key);
            this.campaignMessage = pending ? '通关待同步，点击刷新进度补交' :
                error instanceof Error ? error.message : '读取主线进度失败';
            if (pending) {
                this.highestCleared = undefined;
                this.campaign.settlement(this.campaignMessage);
            }
        } finally {
            if (connection === this.connection) {
                this.busy = false;
                this.refresh();
            }
        }
    };

    private readonly openBackpack = (): void => {
        const needsLoad = this.screen !== 'expand';
        this.screen = 'backpack';
        this.selectedSlot = undefined;
        this.selectedEquipmentSlot = undefined;
        this.message.string = '';
        if (needsLoad) {
            void this.loadBackpack();
        } else {
            this.refresh();
        }
    };

    private readonly openGM = (): void => {
        if (this.screen !== 'home' || this.busy) return;
        this.camp.resetGM();
        this.screen = 'gm';
        this.message.string = '';
        this.refresh();
        if (this.gm.hasPending(this.accountKey)) {
            void this.runGM();
        }
    };

    private readonly executeGM = (module: GMModule, action: GMAction, values: string[]): void => {
        if (this.screen !== 'gm' || this.busy || this.gm.hasPending(this.accountKey)) {
            return;
        }
        const params = module.parse(values);
        if (params === undefined) {
            this.message.string = module.invalidInput;
            this.refreshCamp();
            return;
        }
        void this.runGM({
            request: { operationId: newOperationId(), action: action.name, params },
            label: action.label,
        });
    };

    private async runGM(operation?: GMOperation): Promise<void> {
        await this.runCampRequest('GM 请求失败', async (connection, account) => {
            const result = await this.gm.execute(connection, account, operation);
            if (this.connection === connection && result) {
                if (result.updated) {
                    // 回到背包页时重新查询，确保显示服务端提交后的格子数据。
                    this.backpack = undefined;
                }
                this.message.string = result.message;
            }
        });
    }

    private readonly loadBackpack = async (): Promise<void> => {
        await this.runCampRequest('背包请求失败', async (connection, account) => {
            const pending = this.pendingExpansions.get(account);
            let result: BackpackResult | undefined;
            let retryError = '';
            if (pending) {
                try {
                    result = await this.sendExpansion(connection, account, pending);
                } catch (error) {
                    retryError = error instanceof Error ? error.message : '扩容结果待确认';
                }
            }
            const growth = this.pendingGrowth.get(account);
            let growthResult: BackpackResult | undefined;
            if (growth && this.connection === connection) {
                try {
                    growthResult = (await this.sendGrowth(connection, account, growth)).result;
                } catch {
                    retryError = '装备成长结果待确认，请再次刷新';
                }
            }
            if (this.connection !== connection) {
                return;
            }
            const response = await connection.request(CommandGetBackpack, GetBackpackRequestSchema, {}, GetBackpackResponseSchema);
            if (this.connection === connection) {
                const selected = this.backpack?.slots.find(({ slot }) => slot === this.selectedSlot);
                if (!selected || !response.backpack?.slots.some(({ slot, itemId }) => slot === selected.slot && itemId === selected.itemId)) {
                    this.selectedSlot = undefined;
                }
                this.backpack = response.backpack;
                this.equipment = response.equipment;
                if (!this.equipment.some(item => item.equipmentSlot === this.selectedEquipmentSlot)) this.selectedEquipmentSlot = undefined;
                if (response.result !== BackpackResult.OK) {
                    this.message.string = backpackErrors[response.result] ?? '读取背包失败';
                } else if (growth && growthResult !== undefined) {
                    this.showGrowthResult(growth.action, growthResult);
                } else if (result !== undefined) {
                    this.showExpansionResult(result);
                } else {
                    this.message.string = retryError;
                }
                if (this.screen === 'expand' && !this.backpack?.nextExpansion) {
                    this.screen = 'backpack';
                }
            }
        });
    };

    private async changeEquipment(unequipSlot?: string): Promise<void> {
        if (this.screen !== 'backpack' || !this.backpack) return;
        const source = unequipSlot ? undefined : this.backpack.slots.find(slot => slot.slot === this.selectedSlot);
        const equipmentSlot = unequipSlot ?? source?.equipmentSlot;
        if (!equipmentSlot) return;
        const equipped = this.equipment.find(item => item.equipmentSlot === equipmentSlot);
        if (unequipSlot && !equipped) return;
        await this.runCampRequest('装备操作失败', async (connection) => {
            try {
                const response = await connection.request(CommandChangeEquipment, ChangeEquipmentRequestSchema, {
                    operationId: newOperationId(), equipmentSlot, source, expectedEquippedItemId: equipped?.itemId ?? 0,
                    expectedLevel: equipped?.growth?.level ?? 0, expectedQuality: equipped?.growth?.quality ?? 0,
                }, ChangeEquipmentResponseSchema);
                if (connection !== this.connection) return;
                this.backpack = response.backpack;
                this.equipment = response.equipment;
                this.selectedSlot = undefined;
                this.selectedEquipmentSlot = !unequipSlot && response.result === BackpackResult.OK ? equipmentSlot : undefined;
                this.message.string = response.result === BackpackResult.OK
                    ? unequipSlot ? '已卸下装备' : '已穿戴装备'
                    : backpackErrors[response.result] ?? '装备操作失败';
            } catch {
                if (connection === this.connection) {
                    this.backpack = undefined;
                    this.equipment = [];
                    this.selectedSlot = undefined;
                    this.selectedEquipmentSlot = undefined;
                    this.message.string = '装备结果待确认，请刷新背包';
                }
            }
        });
    }

    private async growEquipment(action: EquipmentGrowthAction): Promise<void> {
        if (this.screen !== 'backpack' || !this.backpack || !this.accountKey || this.pendingGrowth.has(this.accountKey)) return;
        const source = this.backpack.slots.find(item => item.slot === this.selectedSlot);
        const equipped = this.equipment.find(item => item.equipmentSlot === this.selectedEquipmentSlot);
        const target = source?.growth ? { case: 'source' as const, value: source }
            : equipped?.growth ? { case: 'equipped' as const, value: equipped } : undefined;
        if (!target) return;
        await this.runCampRequest('装备成长失败', async (connection, account) => {
            const operation = { operationId: newOperationId(), action, target };
            this.pendingGrowth.set(account, operation);
            try {
                const response = await this.sendGrowth(connection, account, operation);
                if (this.connection !== connection) return;
                this.backpack = response.backpack;
                this.equipment = response.equipment;
                if (response.result === BackpackResult.SLOT_CHANGED || response.result === BackpackResult.EQUIPMENT_CHANGED) {
                    this.selectedSlot = undefined;
                    this.selectedEquipmentSlot = undefined;
                }
                this.showGrowthResult(action, response.result);
            } catch {
                if (this.connection !== connection) return;
                this.backpack = undefined;
                this.equipment = [];
                this.selectedSlot = undefined;
                this.selectedEquipmentSlot = undefined;
                this.message.string = this.pendingGrowth.has(account) ? '装备成长结果待确认，请刷新背包' : '装备成长请求被拒绝，请刷新背包';
            }
        });
    }

    private async sendGrowth(connection: GameSocket, account: string, operation: GrowthOperation) {
        try {
            const response = await connection.request(CommandGrowEquipment, GrowEquipmentRequestSchema, operation, GrowEquipmentResponseSchema);
            this.pendingGrowth.delete(account);
            return response;
        } catch (error) {
            if (error instanceof GameResponseError) this.pendingGrowth.delete(account);
            throw error;
        }
    }

    private showGrowthResult(action: EquipmentGrowthAction, result: BackpackResult): void {
        const merging = action === EquipmentGrowthAction.MERGE;
        const errors: Partial<Record<BackpackResult, string>> = {
            [BackpackResult.INSUFFICIENT_ITEMS]: merging ? '同款普通 1 级备件不足' : '金币或强化零件不足',
            [BackpackResult.MAX_LEVEL]: '已达当前品质等级上限，请先合成',
            [BackpackResult.MAX_QUALITY]: '已达最高品质',
            [BackpackResult.INVALID_GROWTH]: '无法进行这次装备成长',
        };
        this.message.string = result === BackpackResult.OK
            ? merging ? '合成成功 · 品质提升' : '强化成功 · 等级提升'
            : errors[result] ?? backpackErrors[result] ?? '装备成长失败';
    }

    private readonly onBackpackAction = async (): Promise<void> => {
        const bag = this.backpack;
        if (!bag?.nextExpansion) {
            return;
        }
        if (this.screen === 'backpack') {
            this.screen = 'expand';
            this.selectedSlot = undefined;
            this.message.string = '';
            this.refresh();
            return;
        }
        await this.runCampRequest('扩容请求失败', async (connection, account) => {
            const pending = this.pendingExpansions.get(account);
            const operation = pending ?? { operationId: newOperationId(), expectedLevel: bag.expansionLevel };
            this.pendingExpansions.set(account, operation);
            const result = await this.sendExpansion(connection, account, operation);
            if (this.connection === connection) {
                this.showExpansionResult(result);
            }
        });
    };

    private async rearrangeBackpack(move?: { from: number; to: number }): Promise<void> {
        const bag = this.backpack;
        if (this.screen !== 'backpack' || !bag) {
            return;
        }
        const source = move && bag.slots.find((slot) => slot.slot === move.from);
        if (move && (!source || move.from === move.to)) {
            return;
        }
        const action = move ? '移动' : '整理';
        await this.runCampRequest(action + '背包失败', async (connection) => {
            const operationId = newOperationId();
            try {
                const response = move
                    ? await connection.request(CommandMoveBackpackSlot, MoveBackpackSlotRequestSchema, {
                        operationId, source,
                        target: bag.slots.find((slot) => slot.slot === move.to) ?? { slot: move.to },
                    }, MoveBackpackSlotResponseSchema)
                    : await connection.request(CommandOrganizeBackpack, OrganizeBackpackRequestSchema, {
                        operationId,
                    }, OrganizeBackpackResponseSchema);
                if (this.connection === connection) {
                    this.backpack = response.backpack;
                    const destination = response.backpack?.slots.find(slot => slot.slot === move?.to);
                    this.selectedSlot = response.result === BackpackResult.OK && destination?.itemId === source?.itemId
                        ? destination?.slot : undefined;
                    if (this.selectedSlot !== undefined) this.selectedEquipmentSlot = undefined;
                    this.message.string = response.result === BackpackResult.OK
                        ? action + '成功' : backpackErrors[response.result] ?? action + '失败';
                }
            } catch {
                if (this.connection === connection) {
                    this.backpack = undefined;
                    this.selectedSlot = undefined;
                    throw new Error(action + '结果待确认，请刷新背包');
                }
            }
        });
    }

    private async sendExpansion(connection: GameSocket, account: string, operation: Expansion): Promise<BackpackResult> {
        try {
            const response = await connection.request(CommandExpandBackpack, ExpandBackpackRequestSchema, operation, ExpandBackpackResponseSchema);
            if (this.connection === connection) {
                this.pendingExpansions.delete(account);
                this.backpack = response.backpack;
            }
            return response.result;
        } catch (error) {
            if (this.connection === connection && error instanceof GameResponseError && error.code === operationConflictCode) {
                this.pendingExpansions.delete(account);
                this.backpack = undefined;
                throw new Error('扩容操作已冲突，请刷新背包');
            }
            throw error;
        }
    }

    private showExpansionResult(result: BackpackResult): void {
        if (result === BackpackResult.OK || result === BackpackResult.LEVEL_CHANGED || result === BackpackResult.MAX_LEVEL) {
            this.screen = 'backpack';
        }
        this.message.string = result === BackpackResult.OK ? '扩容成功' : backpackErrors[result] ?? '扩容失败';
    }

    private async runCampRequest(fallbackError: string, action: (connection: GameSocket, account: string) => Promise<void>): Promise<void> {
        const connection = this.connection;
        const account = this.accountKey;
        if (!connection || !account || (!this.viewingBackpack && this.screen !== 'gm') || this.busy) {
            return;
        }
        this.busy = true;
        this.message.string = '';
        this.refresh();
        try {
            await action(connection, account);
        } catch (error) {
            if (this.connection === connection) {
                this.message.string = error instanceof Error ? error.message : fallbackError;
            }
        } finally {
            if (this.connection === connection) {
                this.busy = false;
                this.refresh();
            }
        }
    }

    private makeInput(placeholder: string, y: number, password = false): EditBox {
        const field = node(this.form, placeholder, 0, y, fieldWidth, fieldHeight);
        // EditBox 会在自身节点添加 Sprite，圆角背景由子节点绘制。
        const background = card(field, 0, 0, fieldWidth, fieldHeight, fieldBorder, 9);
        card(background, 0, 0, fieldWidth - 4, fieldHeight - 4, lobbyWhite, 7);
        // EditBox 启用时会根据输入模式创建 Web 输入元素。
        field.active = false;
        const input = field.addComponent(EditBox);
        input.inputMode = EditBox.InputMode.SINGLE_LINE;
        if (password) {
            input.inputFlag = EditBox.InputFlag.PASSWORD;
        }
        input.maxLength = -1;
        input.placeholder = placeholder;
        field.active = true;
        for (const label of [input.textLabel, input.placeholderLabel]) {
            if (label) {
                label.fontSize = 20;
                label.lineHeight = 25;
                label.color = label === input.textLabel ? lobbyOutline : muted;
                label.horizontalAlign = Label.HorizontalAlign.LEFT;
                label.verticalAlign = Label.VerticalAlign.CENTER;
                label.overflow = Label.Overflow.CLAMP;
                const transform = label.node.getComponent(UITransform)!;
                transform.setAnchorPoint(0, 1);
                transform.setContentSize(fieldWidth - 28, fieldHeight);
                label.node.setPosition(14 - fieldWidth / 2, fieldHeight / 2);
            }
        }
        field.on(EditBox.EventType.EDITING_RETURN, this.onSubmit, this);
        useIOSInlineInput(input, this.form.parent!);
        return input;
    }

    private makeButton(text: string, x: number, y: number, width: number, height: number, click: () => void,
        parent = this.form, clickSound = true): AccountButton {
        const target = node(parent, text, x, y, width, height);
        const face = target.addComponent(Graphics);
        const caption = label(target, text, 0, 0, width - 16, height >= 50 ? 22 : 16, lobbyWhite, true);
        const control = target.addComponent(Button);
        control.target = target;
        control.transition = Button.Transition.SCALE;
        control.zoomScale = 0.96;
        target.on(Button.EventType.CLICK, () => {
            if (clickSound) playSound('click');
            click.call(this);
        });
        return { control, text: caption, face };
    }

    private paintButton({ face, text }: AccountButton, fill: Color, main = false): void {
        const { width, height } = face.node.getComponent(UITransform)!.contentSize;
        face.clear();
        if (main) {
            rect(face, -width / 2, -height / 2, width, height, lobbyOutline, 11);
            rect(face, 4 - width / 2, 4 - height / 2, width - 8, height - 8, fill === lobbyGold ? goldShade : fieldBorder, 8);
            rect(face, 4 - width / 2, 9 - height / 2, width - 8, height - 13, fill, 8);
            if (fill === lobbyGold) rect(face, 14 - width / 2, height / 2 - 11, width - 28, 3, buttonShine, 2);
        } else {
            rect(face, -width / 2, -height / 2, width, height, fill, 7);
        }
        text.color = fill === lobbyPurple ? lobbyWhite : fill === disabledFill ? muted : lobbyOutline;
        text.node.setPosition(0, main ? 2 : 0);
    }
}

if (isNativeBuild && sys.os === sys.OS.OSX) {
    // Creator 命令行打包可能裁掉场景中的脚本组件，原生启动时补挂。
    director.on(Director.EVENT_AFTER_SCENE_LAUNCH, (scene: Scene) => {
        if (scene.name !== 'Main') return;
        const canvas = scene.getChildByName('Canvas');
        if (canvas && !canvas.getComponent(AccountPanel)) canvas.addComponent(AccountPanel);
    });
}
