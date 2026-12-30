import { isMyGo } from "mygo-runtime";
import { events, VelaService, type Status as UpdateStatus } from "$lib/generated/mygo";

/** 应用更新状态在外壳与设置面板间共享，后台检查无需重新进入设置即可显示。 */
export const applicationUpdate = $state({
  status: null as UpdateStatus | null,
});

/** 区分并发读取代次，避免较早的自动轮询覆盖手动检查或下载结果。 */
let revision = 0;
let checking = 0;

/** 读取宿主状态；手动检查在途时跳过，由检查结果直接更新同一状态。 */
export async function refreshApplicationUpdate(): Promise<void> {
  if (checking > 0) return;
  const request = ++revision;
  const status = await VelaService.applicationUpdate();
  if (request === revision && checking === 0) applicationUpdate.status = status;
}

/** 手动检查复用宿主状态机；后台检查在途时等待同一次结果，不并发请求更新源。 */
export async function checkApplicationUpdate(): Promise<UpdateStatus> {
  const request = ++revision;
  checking++;
  try {
    const status = await VelaService.checkApplicationUpdate();
    if (request === revision) applicationUpdate.status = status;
    return status;
  } finally {
    checking--;
  }
}

/** 应用生命周期内同步宿主状态；后台同步失败保留上次结果，不冒充已经是最新版。 */
export function observeApplicationUpdate(): () => void {
  if (!isMyGo()) return () => {};
  let stopped = false;
  let reading = false;
  let rechecking = false;
  const read = async (): Promise<void> => {
    if (stopped || reading) return;
    reading = true;
    try {
      if (checking > 0) return;
      const request = ++revision;
      const status = await VelaService.applicationUpdate();
      if (!stopped && request === revision && checking === 0) {
        applicationUpdate.status = status;
      }
    } catch {
      // 后台同步失败保留上次状态；用户进入设置时仍可手动检查并看到明确原因。
    } finally {
      reading = false;
    }
  };
  /** 窗口恢复可见时通知宿主做节流复查，保证切回应用时能及时拿到更高版本而不只依赖 15 分钟周期。 */
  const recheckStale = (): void => {
    if (stopped || rechecking || checking > 0) return;
    rechecking = true;
    void VelaService.checkStaleApplicationUpdate()
      .then((status) => {
        if (!stopped && checking === 0) applicationUpdate.status = status;
      })
      .catch(() => {})
      .finally(() => { rechecking = false; });
  };
  const visible = (): void => {
    if (!document.hidden) {
      void read();
      recheckStale();
    }
  };
  // 启动后的首次后台检查在宿主中延迟执行，短暂后再同步一次以尽快显示新版提示。
  const startup = setTimeout(() => void read(), 8_000);
  const timer = setInterval(() => void read(), 30_000);
  document.addEventListener("visibilitychange", visible);
  const unsubscribe = events.windowVisible.on(visible);
  void read();
  return () => {
    stopped = true;
    clearTimeout(startup);
    clearInterval(timer);
    document.removeEventListener("visibilitychange", visible);
    unsubscribe();
  };
}
