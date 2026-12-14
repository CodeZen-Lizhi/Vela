<script lang="ts">
  import { brands } from "./brands";
  /** 厂商标识优先使用本地品牌图标，未收录时回退到名称首字。 */
  let { id, initial }: { id: string; initial: string } = $props();
  const logo = $derived(brands.find((brand) => brand.id === id)?.logo);
</script>

<span class="model-brand" data-brand={id} aria-hidden="true">
  {#if logo}
    <span class="mark" style:mask-image={`url("${logo}")`}></span>
  {:else}{initial}{/if}
</span>

<style>
  .mark {
    width: 60%;
    height: 60%;
    background: currentColor;
    mask: center / contain no-repeat;
  }
</style>
