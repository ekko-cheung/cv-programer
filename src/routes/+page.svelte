<script lang="ts">
  import { invoke, convertFileSrc } from "@tauri-apps/api/core";
  import { listen } from "@tauri-apps/api/event";
  import { onMount, tick } from "svelte";
  import { combo, isMac } from "$lib/platform";
  import { applyFonts, type Appearance } from "$lib/appearance";

  type Item = {
    id: number;
    kind: string;
    category: string;
    preview: string;
    blob: string | null;
    copied_at: number;
    source_app: string | null;
    size_bytes: number | null;
    file_count: number | null;
    pinned: boolean;
    sync: boolean;
  };
  type Count = { category: string; count: number };

  const TABS = [
    { id: "all", label: "All" },
    { id: "text", label: "Text" },
    { id: "code", label: "Code" },
    { id: "link", label: "Links" },
    { id: "image", label: "Images" },
    { id: "file", label: "Files" },
  ];

  let items = $state<Item[]>([]);
  let counts = $state<Record<string, number>>({});
  let tab = $state("all");
  let query = $state("");
  let sel = $state(0);
  let panelPinned = $state(false);
  let updatingPanelPin = false;
  let search: HTMLInputElement;
  let listEl: HTMLDivElement;

  async function load() {
    items = await invoke<Item[]>("list_items", { category: tab, query });
    const c = await invoke<Count[]>("category_counts");
    counts = Object.fromEntries(c.map((x) => [x.category, x.count]));
    sel = Math.min(sel, Math.max(items.length - 1, 0));
  }

  function setTab(id: string) { tab = id; sel = 0; load(); }
  function paste(i: Item) { invoke("paste_item", { id: i.id }); }

  async function toggle(i: Item, key: "pinned" | "sync") {
    await invoke(key === "pinned" ? "set_pinned" : "set_sync", { id: i.id, value: !i[key] });
    load();
  }

  async function togglePanelPin() {
    if (updatingPanelPin) return;
    updatingPanelPin = true;
    const value = !panelPinned;
    try {
      await invoke("set_panel_pinned", { value });
      panelPinned = value;
    } finally {
      updatingPanelPin = false;
    }
  }

  async function remove(i: Item) { await invoke("delete_item", { id: i.id }); load(); }

  function copyTime(ms: number) {
    const date = new Date(ms);
    if (ms <= 0 || !Number.isFinite(date.getTime())) return null;
    const pad = (n: number) => String(n).padStart(2, "0");
    const day = `${String(date.getFullYear()).padStart(4, "0")}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
    const time = [date.getHours(), date.getMinutes(), date.getSeconds()].map(pad).join(":");
    return `${day} ${time}`;
  }

  function contentSize(item: Item) {
    if (item.file_count !== null) {
      return item.file_count === 1 ? "1 file" : `${item.file_count} files`;
    }
    const bytes = item.size_bytes;
    let size = null;
    if (bytes !== null) {
      if (bytes >= 1024 ** 2) size = `${(bytes / 1024 ** 2).toFixed(1)} MiB`;
      else if (bytes >= 1024) size = `${(bytes / 1024).toFixed(1)} KiB`;
      else size = `${bytes} B`;
    }
    const dimensions = item.kind === "image" && /^Image \d+×\d+$/.test(item.preview)
      ? item.preview.slice("Image ".length) : null;
    return [dimensions, size].filter(Boolean).join(" · ") || "Unknown size";
  }

  async function move(d: number) {
    sel = Math.max(0, Math.min(items.length - 1, sel + d));
    await tick();
    listEl.querySelector(".row.sel")?.scrollIntoView({ block: "nearest" });
  }

  function onkey(e: KeyboardEvent) {
    const cur = items[sel];
    if (e.key === "ArrowDown") { e.preventDefault(); move(1); }
    else if (e.key === "ArrowUp") { e.preventDefault(); move(-1); }
    else if (e.key === "Enter" && cur && !(e.target instanceof HTMLButtonElement && e.target.classList.contains("panel-pin"))) { e.preventDefault(); paste(cur); }
    else if (e.key === "Escape") invoke("hide_panel");
    else if (e.key === "Tab") { e.preventDefault(); setTab(TABS[(TABS.findIndex((t) => t.id === tab) + (e.shiftKey ? TABS.length - 1 : 1)) % TABS.length].id); }
    else if ((e.metaKey || e.ctrlKey) && e.key === "p" && cur) { e.preventDefault(); toggle(cur, "pinned"); }
    else if ((e.metaKey || e.ctrlKey) && e.key === "Backspace" && cur) { e.preventDefault(); remove(cur); }
    else if ((e.metaKey || e.ctrlKey) && /^[1-9]$/.test(e.key) && items[+e.key - 1]) { e.preventDefault(); paste(items[+e.key - 1]); }
  }

  onMount(() => {
    invoke<{ appearance: Appearance }>("get_settings").then((s) => applyFonts(s.appearance));
    load();
    const focus = () => { search.focus(); search.select(); };
    focus();
    // Native focus is granted asynchronously after the window is shown.
    const timers = [50, 150, 400].map((ms) => setTimeout(() => document.activeElement !== search && focus(), ms));
    // The webview may only receive focus after mount, so refocus when the window gains it.
    window.addEventListener("focus", focus);
    const un = listen("items-changed", load);
    return () => { timers.forEach(clearTimeout); window.removeEventListener("focus", focus); un.then((f) => f()); };
  });
</script>

<svelte:window onkeydown={onkey} />

<main>
  <header>
    <input bind:this={search} bind:value={query} oninput={() => { sel = 0; load(); }} placeholder="Search clipboard history…" spellcheck="false" autocomplete="off" />
    <button
      class="panel-pin"
      aria-label="Pin clipboard window"
      aria-pressed={panelPinned}
      title={panelPinned ? "Unpin clipboard window" : "Keep clipboard window open when it loses focus"}
      onclick={togglePanelPin}
    >Pin</button>
  </header>
  <nav>
    {#each TABS as t}
      <button class:on={tab === t.id} onclick={() => setTab(t.id)}>
        {t.label}<span>{t.id === "all" ? Object.values(counts).reduce((a, b) => a + b, 0) : (counts[t.id] ?? 0)}</span>
      </button>
    {/each}
  </nav>
  <div class="list" bind:this={listEl}>
    {#each items as it, idx (it.id)}
      {@const copied = copyTime(it.copied_at)}
      <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
      <div class="row" class:sel={idx === sel} onmousemove={() => (sel = idx)} ondblclick={() => paste(it)} onclick={() => paste(it)}>
        <span class="tag {it.category}">{it.category}</span>
        <div class="body">
          {#if it.kind === "image" && it.blob}
            <img src={convertFileSrc(it.blob)} alt={it.preview} loading="lazy" />
          {:else}
            <div class="text" class:mono={it.category === "code"}>{it.preview}</div>
          {/if}
          <div class="details">
            <span class="source" title={it.source_app ?? "Unknown source"}>{it.source_app ?? "Unknown source"}</span>
            <span aria-hidden="true">·</span>
            <span>{contentSize(it)}</span>
            <span aria-hidden="true">·</span>
            {#if copied}
              <time datetime={copied.replace(" ", "T")}>{copied}</time>
            {:else}
              <span>Unknown copy time</span>
            {/if}
          </div>
        </div>
        <div class="acts">
          <button title="Sync" class:active={it.sync} onclick={(e) => { e.stopPropagation(); toggle(it, "sync"); }}>☁</button>
          <button title="Pin ({combo('P')})" class:active={it.pinned} onclick={(e) => { e.stopPropagation(); toggle(it, "pinned"); }}>📌</button>
          <button title="Delete" onclick={(e) => { e.stopPropagation(); remove(it); }}>✕</button>
        </div>
        {#if idx < 9}<kbd>{combo(String(idx + 1))}</kbd>{/if}
      </div>
    {:else}
      <div class="empty">Nothing here yet — copy something.</div>
    {/each}
  </div>
  <footer><span>↑↓ select</span><span>{isMac ? "↵" : "Enter"} paste</span><span>{isMac ? "⇥" : "Tab"} category</span><span>{combo("P")} pin</span><span>{isMac ? "esc" : "Esc"} close</span><button class="gear" title="Settings" onclick={() => invoke("open_settings")}>⚙</button></footer>
</main>

<style>
  main { display: flex; flex-direction: column; height: 100vh; }
  header { display: flex; gap: 8px; padding: 14px 14px 8px; }
  input { flex: 1; min-width: 0; padding: 10px 14px; border-radius: 10px; border: 1px solid var(--line); background: var(--chip); outline: none; user-select: text; }
  input:focus { border-color: var(--accent); }
  .panel-pin { padding: 0 12px; border: 1px solid var(--line); border-radius: 10px; background: var(--chip); }
  .panel-pin:hover { background: var(--hover); }
  .panel-pin[aria-pressed="true"] { background: var(--accent); border-color: var(--accent); color: var(--accent-fg); }
  nav { display: flex; gap: 4px; padding: 0 14px 8px; border-bottom: 1px solid var(--line); }
  nav button { padding: 5px 10px; border-radius: 8px; color: var(--muted); display: flex; gap: 6px; align-items: center; }
  nav button span { font-size: 11px; opacity: 0.7; }
  nav button:hover { background: var(--hover); }
  nav button.on { background: var(--accent); color: var(--accent-fg); }
  .list { flex: 1; overflow-y: auto; padding: 6px; }
  .row { display: flex; align-items: center; gap: 10px; padding: 8px 10px; border-radius: 10px; cursor: default; min-height: 44px; }
  .row.sel { background: var(--hover); }
  .tag { font-size: 10px; text-transform: uppercase; letter-spacing: 0.04em; padding: 2px 7px; border-radius: 6px; background: var(--chip); color: var(--muted); width: 48px; text-align: center; flex: none; }
  .tag.code { color: #2f9e6e; } .tag.link { color: #2f7be0; } .tag.image { color: #d9822b; } .tag.file { color: #b04fd0; }
  .body { flex: 1; min-width: 0; }
  .text { display: -webkit-box; -webkit-line-clamp: 2; line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; word-break: break-all; white-space: pre-wrap; max-height: 2.8em; }
  .mono { font-family: var(--font-mono); font-size: 12px; }
  img { max-height: 72px; max-width: 100%; border-radius: 6px; display: block; }
  .details { display: flex; align-items: baseline; gap: 6px; margin-top: 3px; font-size: 11px; color: var(--muted); white-space: nowrap; }
  .source { min-width: 0; overflow: hidden; text-overflow: ellipsis; }
  .details time { font-variant-numeric: tabular-nums; }
  .acts { display: flex; flex: none; gap: 2px; visibility: hidden; }
  .row.sel .acts { visibility: visible; }
  .acts button { padding: 2px 5px; border-radius: 6px; opacity: 0.5; font-size: 12px; }
  .acts button:hover, .acts button.active { opacity: 1; background: var(--chip); }
  kbd { font: 11px var(--font-mono); color: var(--muted); flex: none; min-width: 28px; text-align: right; white-space: nowrap; }
  .empty { text-align: center; color: var(--muted); padding: 60px 0; }
  .gear { margin-left: 6px; opacity: 0.6; font-size: 13px; } .gear:hover { opacity: 1; }
  footer { align-items: center; display: flex; gap: 14px; justify-content: center; padding: 8px; border-top: 1px solid var(--line); color: var(--muted); font-size: 11px; }
</style>
