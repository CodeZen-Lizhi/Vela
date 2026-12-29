<script lang="ts">
  import * as Dialog from "$lib/components/ui/dialog";
  import { needsDiscardConfirmation } from "$lib/settings/dirty";
  import { events } from "$lib/generated/mygo";
  import { isMyGo } from "mygo-runtime";
  import { onMount, tick } from "svelte";
  import OverviewPage from "$lib/overview/OverviewPage.svelte";
  import { observeAttention } from "$lib/overview/attention.svelte";
  // 关注状态由外壳持有，切页继续观察已知倍率变化。
  onMount(observeAttention);
  // 原生通知点击后定位总览，保留倍率事项的未读状态。
  onMount(() => {
    if (!isMyGo()) return;
    return events.attentionClicked.on(() => requestPage("总览", true));
  });
  import { applicationUpdate, observeApplicationUpdate } from "$lib/settings/application-update.svelte";
  // 应用更新状态由外壳持续同步，侧栏在未进入设置时也能发现新版本。
  onMount(observeApplicationUpdate);
  import { Button } from "$lib/components/ui/button";
  import { Badge } from "$lib/components/ui/badge";
  import { Toaster } from "$lib/components/ui/sonner";
  import { toast } from "svelte-sonner";
  import { mergeProps } from "bits-ui";
  import { Hint } from "$lib/components/ui/tooltip";
  import { Provider as TooltipProvider } from "$lib/components/ui/tooltip";
  import {
    Box,
    Settings2,
    LayoutDashboard,
    Waypoints,
    Network,
    ScrollText,
    ShieldCheck,
    FlaskConical,
  } from "@lucide/svelte";
  import * as Resizable from "$lib/components/ui/resizable";
  import VelaMark from "$lib/components/VelaMark.svelte";
  import VerificationPage from "$lib/verification/VerificationPage.svelte";
  import RecordsPage from "$lib/records/RecordsPage.svelte";
  import ModelsPage from "$lib/models/ModelsPage.svelte";
  import ProvidersPage from "$lib/providers/ProvidersPage.svelte";
  import SchedulingPage from "$lib/scheduling/SchedulingPage.svelte";
  import PrivacyStats from "$lib/records/PrivacyStats.svelte";
  import SettingsPage from "$lib/settings/SettingsPage.svelte";
  import { settingsSections, type SettingsSection } from "$lib/settings/sections";
  /** 当前显示的顶级页面，默认打开已接入真实统计的总览。 */
  let page = $state("总览");
  /** 设置子分类是否展开；已在设置页时由侧栏入口切换。 */
  let settingsExpanded = $state(false);
  /** 默认168、最大240；最小72并避让系统按钮组，分栏内部使用百分比。 */
  const sidebarMax = 240, sidebarDefault = 168;
  let sidebarMin = $state(72);
  /** 容器与侧栏实测宽度，文字所需宽度按当前字体及实际菜单测量。 */
  let shellWidth = $state(0), sidebarWidth = $state(sidebarDefault), labelWidth = $state(160);
  /** 已挂载侧栏节点，用于观察实际宽度与文字尺寸，离开时释放观察。 */
  let sidebarElement = $state<HTMLElement>();
  /** 文字无法单行完整容纳时整体切换为图标，恢复时不改变当前页面。 */
  const sidebarCollapsed = $derived(sidebarWidth + 0.5 < labelWidth);

  $effect(() => {
    const element = sidebarElement;
    if (!element) return;
    /** 按基础菜单完整单行所需空间决定模式，不让隐藏的设置子菜单改变阈值。 */
    const measureSidebar = (): void => {
      sidebarWidth = element.getBoundingClientRect().width;
      const style = getComputedStyle(element);
      const controlsWidth = parseFloat(style.getPropertyValue("--mygo-titlebar-inset-left")) || 0;
      sidebarMin = Math.max(72, controlsWidth + 8);
      const inset = parseFloat(style.paddingLeft) + parseFloat(style.paddingRight) + 1;
      const widths = [...element.querySelectorAll<HTMLElement>(".nav-item")].map((item) => {
        const text = item.querySelector<HTMLElement>("span");
        const itemStyle = getComputedStyle(item);
        return (text?.scrollWidth ?? 0) + (item.querySelector("svg")?.getBoundingClientRect().width ?? 16) + parseFloat(itemStyle.columnGap) + 2 * parseFloat(style.getPropertyValue("--sidebar-nav-inset"));
      });
      labelWidth = Math.ceil(inset + Math.max(...widths));
    };
    // 显隐文字会改变被观察节点的尺寸，下一轮事件测量避免同轮ResizeObserver反馈，也支持后台窗口。
    let measurement: ReturnType<typeof setTimeout>;
    const observer = new ResizeObserver(() => {
      clearTimeout(measurement);
      measurement = setTimeout(measureSidebar, 0);
    });
    observer.observe(element);
    for (const label of element.querySelectorAll(".nav-item span")) observer.observe(label);
    measureSidebar();
    return () => {
      observer.disconnect();
      clearTimeout(measurement);
    };
  });
  /** 设置子分类由外壳持有，侧栏、面包屑与内容面板共用。 */
  let settingsSection = $state<SettingsSection>("general");
  /** 已实现入口正常导航，其余模块保持明确的待开发状态。 */
  const navigation = [
    { name: "总览", icon: LayoutDashboard, enabled: true },
    { name: "供应商", icon: Network, enabled: true },
    { name: "模型", icon: Box, enabled: true },
    { name: "调度", icon: Waypoints, enabled: true },
    { name: "模型验证", icon: FlaskConical, enabled: true },
    { name: "使用记录", icon: ScrollText, enabled: true },
    { name: "脱敏记录", icon: ShieldCheck, enabled: true },
  ];
  /** 只有后台已经发现版本时才显示侧栏提示；下载和待重启继续沿用同一提示位置。 */
  const updatePhase = $derived(applicationUpdate.status?.phase ?? "");
  const updateVisible = $derived(["available", "downloading", "ready"].includes(updatePhase));
  const updateLabel = $derived(updatePhase === "ready" ? "待重启" : updatePhase === "downloading" ? "下载中" : "新版");
  /** 面包屑末级显示的设置分类名称。 */
  const sectionName = $derived(
    settingsSections.find((section) => section.id === settingsSection)?.name,
  );

  /** 全应用共用顶部轻量消息，带信息图标；连续操作更新同一条反馈，3.5秒后自动关闭。 */
  function notify(message: string): void {
    toast.info(message, { id: "vela-feedback", duration: 3500 });
  }

  /** 等待确认时保留原导航意图，原生通知的定位也要等用户确认后执行。 */
  let pendingNavigation = $state<(() => void) | null>(null);

  /** 所有主页面入口共用此处，确认前保持设置表单挂载。 */
  function requestPage(target: string, focusAttention = false): void {
    if (pendingNavigation) return;
    const navigate = () => {
      page = target;
      if (focusAttention) void tick().then(() => {
        document.querySelector(".overview-attention")?.scrollIntoView({ block: "center" });
      });
    };
    if (needsDiscardConfirmation(page, target)) pendingNavigation = navigate;
    else navigate();
  }

  /** 点击“设置”进入常规并展开子分类；已在设置页时再次点击切换收起或展开。 */
  function toggleSettings(): void {
    if (page !== "设置") {
      openSettings();
      return;
    }
    settingsExpanded = !settingsExpanded;
  }

  /** 打开指定设置分类并展开侧栏；停留在设置页期间各分类保持挂载，切换分类不丢草稿。 */
  function openSettings(section: SettingsSection = "general"): void {
    settingsSection = section;
    requestPage("设置");
    settingsExpanded = true;
  }
</script>

<svelte:head
  ><title>Vela · {page === "模型" ? "模型管理" : page}</title></svelte:head
>
<TooltipProvider>
<div class="app-shell" class:sidebar-collapsed={sidebarCollapsed} bind:clientWidth={shellWidth}>
  {#if shellWidth > 0}
  <Resizable.PaneGroup direction="horizontal" keyboardResizeBy={800 / shellWidth} class="app-panels">
  <Resizable.Pane defaultSize={sidebarDefault / shellWidth * 100} minSize={sidebarMin / shellWidth * 100} maxSize={sidebarMax / shellWidth * 100}>

  <aside class="sidebar" id="app-sidebar" aria-label="侧栏" bind:this={sidebarElement}>
    <div class="sidebar-header">
      <div class="sidebar-brand">
        <span class="text-primary"><VelaMark class="size-7" /></span>
        <p class="text-xl font-bold tracking-tight">Vela</p>
      </div>

    </div>
    <nav aria-label="主导航" class="flex flex-col gap-1">
      {#each navigation as item}<Hint side="right" overflowOnly={false} text={sidebarCollapsed ? item.name : undefined}>{#snippet children(hintProps0)}<Button {...mergeProps(hintProps0, { onclick: () => requestPage(item.name) })}
          variant="navigation" size="navigation"
          class="nav-item"
          aria-label={item.name}
          aria-current={page === item.name ? "page" : undefined}

          disabled={!item.enabled}

          ><item.icon class="size-4" aria-hidden="true" /><span>{item.name}</span></Button
        >{/snippet}</Hint>{/each}
    </nav>
    <div class="settings-nav">
      <Hint side="right" overflowOnly={false} text={sidebarCollapsed ? "设置" : undefined}>{#snippet children(hintProps1)}<Button {...mergeProps(hintProps1, { onclick: toggleSettings })}
        class="nav-item relative w-full"
        variant="navigation" size="navigation"
        aria-label={updateVisible ? `设置，${updateLabel}${applicationUpdate.status?.version ? ` ${applicationUpdate.status.version}` : ""}` : "设置"}

        aria-current={page === "设置" ? "page" : undefined}
        aria-expanded={page === "设置" && settingsExpanded && !sidebarCollapsed}
        aria-controls={page === "设置" && settingsExpanded && !sidebarCollapsed ? "settings-subnav" : undefined}

        ><Settings2 class="size-4" aria-hidden="true" /><span>设置</span>{#if updateVisible}<Badge variant={updatePhase === "ready" ? "positive" : "info"} class="update-badge ml-auto" aria-hidden="true">{updateLabel}</Badge><span class="update-dot" aria-hidden="true"></span>{/if}</Button
      >{/snippet}</Hint>
      {#if page === "设置" && settingsExpanded && !sidebarCollapsed}
        <nav id="settings-subnav" class="settings-subnav" aria-label="设置分类">
          {#each settingsSections as section}
            <Button
              variant="subnavigation" size="subnavigation"
              aria-current={settingsSection === section.id ? "page" : undefined}
              onclick={() => openSettings(section.id)}>{section.name}</Button
            >
          {/each}
        </nav>
      {/if}
    </div>
    <p class="px-3 pt-4 text-xs text-muted-foreground">Vela {import.meta.env.VITE_VELA_VERSION}</p>
  </aside>
  </Resizable.Pane>
  <Resizable.Handle  aria-label="调整侧栏宽度"  />
  <Resizable.Pane>
  <div class="app-workspace">
    <header class="app-titlebar">
      {#if page === "设置"}<p class="text-xs text-muted-foreground">
        设置 <span class="mx-2 text-border">/</span><span class="text-foreground">{sectionName}</span>
      </p>{/if}
    </header>
    <main class="app-main">
      {#if page === "总览"}<OverviewPage {notify} navigate={(target) => { if (target === "providers") requestPage("供应商"); else openSettings("connection"); }} />{:else if page === "供应商"}<ProvidersPage {notify} />{:else if page === "模型"}<ModelsPage {notify} />{:else if page === "调度"}<SchedulingPage
          {notify}
        />{:else if page === "使用记录"}<RecordsPage {notify} />{:else if page === "模型验证"}<VerificationPage {notify} />{:else if page === "脱敏记录"}<PrivacyStats />{:else}<SettingsPage
          section={settingsSection}
          {notify}
        />{/if}
    </main>
  </div>
  </Resizable.Pane>
  </Resizable.PaneGroup>
  {/if}
</div>
<Dialog.Root open={!!pendingNavigation} onOpenChange={(open) => { if (!open) pendingNavigation = null; }}>
  <Dialog.Content>
    <Dialog.Header>
      <Dialog.Title>放弃未保存的设置更改？</Dialog.Title>
      <Dialog.Description>部分设置尚未保存，离开后这些草稿将丢失。</Dialog.Description>
    </Dialog.Header>
    <Dialog.Footer>
      <Button variant="outline" onclick={() => pendingNavigation = null}>继续编辑</Button>
      <Button variant="destructive" onclick={() => { pendingNavigation?.(); pendingNavigation = null; }}>放弃修改</Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
<Toaster position="top-center" />

</TooltipProvider>
