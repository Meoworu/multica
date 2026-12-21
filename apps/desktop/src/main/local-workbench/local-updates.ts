import type { MessageBoxOptions } from "electron";
import { downloadUrl, parseLocalVersion, repository, type CheckResult } from "./local-releases";

interface UpdateOptions {
  version: string;
  zh: boolean;
  now: () => number;
  check: (version: string, signal: AbortSignal) => Promise<CheckResult>;
  prompt: (options: MessageBoxOptions, signal: AbortSignal) => Promise<number>;
  open: (url: string) => Promise<void>;
  enable: () => Promise<void>;
  save: (state: UpdateState) => Promise<void>;
}
export interface UpdateState {
  onboardingDone?: boolean;
  snoozedUntil?: Record<string, number>;
}

export class LocalUpdates {
  private started = false;
  private active?: { abort: AbortController; manual: boolean; done: Promise<void> };
  private onboarding?: AbortController;
  private writes = Promise.resolve();

  constructor(private options: UpdateOptions, private state: UpdateState) {}

  private text(zh: string, en: string) {
    return this.options.zh ? zh : en;
  }

  private async persist(change: UpdateState, signal: AbortSignal) {
    this.state = { ...this.state, ...change };
    const snapshot = this.state;
    const write = this.writes.then(() => this.options.save(snapshot));
    this.writes = write.catch(() => {});
    try { await write; } catch { await this.saveError(signal); }
  }

  private async saveError(signal: AbortSignal) {
    if (!signal.aborted) await this.options.prompt({
      message: this.text("无法保存更新偏好，请重试。", "Could not save update preferences. Try again."),
    }, signal);
  }

  async start(enabled: boolean) {
    if (this.started) return;
    this.started = true;
    const controller = new AbortController();
    const { signal } = controller;
    this.onboarding = controller;
    try {
      if (!this.state.onboardingDone) {
        if (!enabled) {
          const choice = await this.options.prompt({
            message: this.text("启动时自动检查更新？", "Check for updates at startup?"),
            detail: this.text("将访问 GitHub 上的 ", "This contacts GitHub for ") + repository,
            buttons: this.options.zh ? ["开启", "保持关闭"] : ["Enable", "Keep Off"],
            defaultId: 1, cancelId: 1,
          }, signal);
          if (signal.aborted) return;
          if (choice === 0) {
            try { await this.options.enable(); enabled = true; }
            catch { await this.saveError(signal); }
          }
        }
        if (!signal.aborted) await this.persist({ onboardingDone: true }, signal);
      }
      if (enabled && !signal.aborted) await this.run(false);
    } finally {
      this.onboarding = undefined;
    }
  }

  async changed(enabled: boolean) {
    this.onboarding?.abort();
    if (!enabled && !this.active?.manual) this.cancel();
    if (!this.state.onboardingDone) await this.persist({ onboardingDone: true }, new AbortController().signal);
  }

  cancel() {
    this.onboarding?.abort();
    this.active?.abort.abort();
    this.active = undefined;
  }

  manual() { return this.run(true); }

  private run(manual: boolean) {
    if (this.active) {
      this.active.manual ||= manual;
      return this.active.done;
    }
    const active = { abort: new AbortController(), manual, done: Promise.resolve() };
    this.active = active;
    active.done = this.inspect(active).finally(() => {
      if (this.active === active) this.active = undefined;
    });
    return active.done;
  }

  private async inspect(active: { abort: AbortController; manual: boolean }) {
    const { signal } = active.abort;
    const { check, version, prompt, zh, now } = this.options;
    while (!signal.aborted) {
      const result = await check(version, signal);
      if (signal.aborted) return;
      if (result.kind === "available") {
        const item = result.candidate;
        if (!active.manual && (this.state.snoozedUntil?.[item.version] ?? 0) > now()) return;
        const choice = await prompt({
          message: `Multica Local · ${version} → ${item.version}`,
          detail: repository + "\n\n" + (item.summary || this.text("暂无发布说明", "No release notes.")),
          buttons: zh ? ["下载新版", "稍后提醒", "关闭"] : ["Download Update", "Remind Me Later", "Close"],
          defaultId: 2, cancelId: 2,
        }, signal);
        if (signal.aborted) return;
        if (choice === 1) {
          const time = now();
          const deadlines = Object.entries(this.state.snoozedUntil ?? {}).filter(([, until]) => until > time);
          await this.persist({ snoozedUntil: { ...Object.fromEntries(deadlines), [item.version]: time + 86_400_000 } }, signal);
        }
        if (choice === 0 && parseLocalVersion(item.version) && item.url === downloadUrl(item.version)) {
          try {
            await this.options.open(item.url);
          } catch {
            if (signal.aborted) return;
            const retry = await prompt({
              message: this.text("无法打开浏览器", "Could not open the browser"),
              buttons: zh ? ["重新检查", "关闭"] : ["Check Again", "Close"], cancelId: 1,
            }, signal);
            if (retry === 0) { active.manual = true; continue; }
            return;
          }
          if (!signal.aborted) await prompt({
            message: this.text(
              "请等任务结束后退出 Multica Local，打开 DMG，将应用拖入‘应用程序’并选择替换，然后重新打开。",
              "Wait for tasks to finish, quit Multica Local, open the DMG, drag the app into Applications, choose Replace, then reopen it.",
            ),
            detail: this.text("链接失效时，请从菜单重新检查更新。", "If the link expires, check for updates again from the menu."),
          }, signal);
        }
        return;
      }
      if (!active.manual) return;
      const messages = {
        current: this.text("已是最新版本", "You’re up to date"),
        invalidCurrent: this.text("无法识别当前版本", "Unrecognized app version"),
        noRelease: this.text("暂无本地版正式发布", "No public local releases found"),
        invalidTag: this.text("发布标签格式错误", "Invalid release tag"),
        invalidAsset: this.text("安装包缺失或与发布版本不匹配", "Missing or incompatible installer"),
        unavailable: this.text("暂时无法检查更新", "Unable to check for updates right now"),
      };
      const retry = result.kind === "unavailable";
      const choice = await prompt({
        message: messages[result.kind], detail: repository + " · " + version,
        ...(retry && { buttons: zh ? ["重试", "关闭"] : ["Retry", "Close"], cancelId: 1 }),
      }, signal);
      if (!retry || choice !== 0) return;
    }
  }
}
