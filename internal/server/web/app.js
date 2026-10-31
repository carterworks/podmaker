(() => {
  "use strict";

  const ui = {
    form: document.getElementById("add-form"),
    input: document.getElementById("video-url"),
    addButton: document.getElementById("add-button"),
    addLabel: document.getElementById("add-button-label"),
    feedUrl: document.getElementById("feed-url"),
    copyFeed: document.getElementById("copy-feed"),
    copyLabel: document.getElementById("copy-feed-label"),
    episodeList: document.getElementById("episode-list"),
    episodeCount: document.getElementById("episode-count"),
    libraryMeta: document.getElementById("library-meta"),
    emptyState: document.getElementById("empty-state"),
    template: document.getElementById("episode-template"),
    toasts: document.getElementById("toasts"),
    dialog: document.getElementById("confirm-dialog"),
    dialogTitle: document.getElementById("confirm-title"),
  };

  const statusLabels = {
    queued: "Queued",
    working: "Processing",
    ready: "Ready",
    failed: "Failed",
  };

  const dateThisYear = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric" });
  const dateWithYear = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", year: "numeric" });

  let state = { title: "", description: "", author: "", feedUrl: "", episodes: [] };
  let pollTimer = null;
  let copyLabelTimer = null;
  let loading = false;

  async function request(path, options = {}) {
    const response = await fetch(path, { credentials: "same-origin", ...options });
    if (!response.ok) {
      const message = (await response.text()).trim();
      throw new Error(message || `Request failed (${response.status})`);
    }
    if (response.status === 204) return null;
    return response.json();
  }

  async function load({ silent = false } = {}) {
    if (loading) return;
    loading = true;
    try {
      const data = await request("/api/state");
      state = data;
      render();
    } catch (error) {
      if (!silent) {
        ui.feedUrl.textContent = "Feed unavailable";
        ui.libraryMeta.textContent = "Server offline";
        toast("Can't reach the server. Retrying…", "error");
      }
    } finally {
      loading = false;
      schedulePoll();
    }
  }

  function render() {
    ui.feedUrl.textContent = state.feedUrl || "Feed unavailable";
    ui.feedUrl.title = state.feedUrl || "";
    ui.copyFeed.disabled = !state.feedUrl;
    ui.episodeCount.textContent = String(state.episodes.length);
    ui.libraryMeta.textContent = summarize(state.episodes);
    renderEpisodes(state.episodes);
    ui.emptyState.hidden = state.episodes.length > 0;
    ui.episodeList.hidden = state.episodes.length === 0;
  }

  function summarize(episodes) {
    if (episodes.length === 0) return "Nothing here yet";

    const ready = episodes.filter((episode) => episode.status === "ready");
    const active = episodes.filter((episode) => episode.status === "queued" || episode.status === "working").length;
    const failed = episodes.filter((episode) => episode.status === "failed").length;
    const parts = [];

    if (ready.length > 0) {
      parts.push(`${ready.length} ready`);
      const bytes = ready.reduce((total, episode) => total + (episode.sizeBytes || 0), 0);
      if (bytes > 0) parts.push(formatBytes(bytes));
    }
    if (active > 0) parts.push(`${active} in progress`);
    if (failed > 0) parts.push(`${failed} failed`);

    return parts.join(" · ");
  }

  function renderEpisodes(episodes) {
    const nodes = new Map(
      Array.from(ui.episodeList.children).map((node) => [node.dataset.episodeId, node])
    );
    const seen = new Set();

    for (const episode of episodes) {
      seen.add(episode.id);
      let node = nodes.get(episode.id);
      if (!node) {
        node = ui.template.content.firstElementChild.cloneNode(true);
        node.dataset.episodeId = episode.id;
        wireEpisode(node, episode.id);
      }
      updateEpisode(node, episode);
      ui.episodeList.append(node);
    }

    for (const [id, node] of nodes) {
      if (!seen.has(id)) node.remove();
    }
  }

  function wireEpisode(node, id) {
    node.querySelector(".btn-delete").addEventListener("click", () => removeEpisode(id));
    node.querySelector(".btn-retry").addEventListener("click", () => retryEpisode(id));
    node.querySelector(".episode__image").addEventListener("error", (event) => {
      node.dataset.imageFailed = event.currentTarget.src;
      node.classList.remove("has-image");
    });
  }

  function updateEpisode(node, episode) {
    const title = episodeTitle(episode);
    node.dataset.status = episode.status;

    node.querySelector(".status-text").textContent = statusLabels[episode.status] || episode.status;

    const link = node.querySelector(".episode__link");
    link.textContent = title;
    if (episode.sourceUrl) {
      link.href = episode.sourceUrl;
    } else {
      link.removeAttribute("href");
    }

    const meta = [
      episode.author,
      formatDuration(episode.durationSeconds),
      episode.sizeBytes ? formatBytes(episode.sizeBytes) : "",
      formatDate(episode.published),
    ].filter(Boolean);
    node.querySelector(".episode__meta").textContent = meta.join(" · ");

    const error = node.querySelector(".episode__error");
    if (episode.status === "failed" && episode.error) {
      error.textContent = episode.error;
      error.hidden = false;
    } else {
      error.textContent = "";
      error.hidden = true;
    }

    const play = node.querySelector(".btn-play");
    if (episode.status === "ready" && episode.mediaUrl) {
      play.href = episode.mediaUrl;
      play.hidden = false;
    } else {
      play.removeAttribute("href");
      play.hidden = true;
    }

    node.querySelector(".btn-retry").hidden = episode.status !== "failed";

    const image = node.querySelector(".episode__image");
    if (episode.imageUrl && episode.status !== "failed") {
      const absolute = new URL(episode.imageUrl, window.location.origin).href;
      if (node.dataset.imageFailed !== absolute) {
        if (image.src !== absolute) image.src = absolute;
        node.classList.add("has-image");
      }
    } else {
      node.classList.remove("has-image");
    }

    node.querySelector(".btn-delete").setAttribute("aria-label", `Remove ${title}`);
  }

  function episodeTitle(episode) {
    if (episode.title) return episode.title;
    if (episode.status === "queued" || episode.status === "working") return "Fetching video details…";
    return episode.sourceUrl || "Untitled episode";
  }

  function formatDuration(totalSeconds) {
    if (!totalSeconds || totalSeconds < 0) return "";
    const hours = Math.floor(totalSeconds / 3600);
    const minutes = Math.floor((totalSeconds % 3600) / 60);
    const seconds = totalSeconds % 60;
    if (hours > 0) return `${hours}h ${String(minutes).padStart(2, "0")}m`;
    if (minutes > 0) return `${minutes}m ${String(seconds).padStart(2, "0")}s`;
    return `${seconds}s`;
  }

  function formatBytes(bytes) {
    const units = ["B", "KB", "MB", "GB"];
    let value = bytes;
    let index = 0;
    while (value >= 1024 && index < units.length - 1) {
      value /= 1024;
      index += 1;
    }
    const rounded = value >= 10 || index === 0 ? Math.round(value) : value.toFixed(1);
    return `${rounded} ${units[index]}`;
  }

  function formatDate(value) {
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return "";
    return date.getFullYear() === new Date().getFullYear()
      ? dateThisYear.format(date)
      : dateWithYear.format(date);
  }

  function schedulePoll(delay) {
    window.clearTimeout(pollTimer);
    const active = state.episodes.some(
      (episode) => episode.status === "queued" || episode.status === "working"
    );
    const wait = typeof delay === "number" ? delay : document.hidden ? 30000 : active ? 2000 : 15000;
    pollTimer = window.setTimeout(() => load({ silent: true }), wait);
  }

  function toast(message, kind = "success") {
    const element = document.createElement("div");
    element.className = kind === "error" ? "toast toast--error" : "toast";
    element.textContent = message;
    ui.toasts.append(element);

    while (ui.toasts.children.length > 3) {
      ui.toasts.firstElementChild.remove();
    }

    window.setTimeout(() => {
      element.classList.add("is-leaving");
      window.setTimeout(() => element.remove(), 220);
    }, 4200);
  }

  function setAdding(adding) {
    ui.addButton.disabled = adding;
    ui.addLabel.textContent = adding ? "Adding…" : "Add episode";
  }

  async function copyText(text) {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return;
    }

    const helper = document.createElement("textarea");
    helper.value = text;
    helper.readOnly = true;
    helper.className = "copy-helper";
    document.body.append(helper);
    helper.select();
    const copied = document.execCommand("copy");
    helper.remove();
    if (!copied) throw new Error("Copy failed");
  }

  function flashCopied() {
    window.clearTimeout(copyLabelTimer);
    ui.copyLabel.textContent = "Copied";
    copyLabelTimer = window.setTimeout(() => {
      ui.copyLabel.textContent = "Copy";
    }, 1600);
  }

  function confirmRemoval(title) {
    if (typeof ui.dialog.showModal !== "function") {
      return Promise.resolve(window.confirm("Remove this episode and delete its audio file?"));
    }

    const shortTitle = title.length > 72 ? `${title.slice(0, 71)}…` : title;
    ui.dialogTitle.textContent = `Remove “${shortTitle}”?`;
    ui.dialog.returnValue = "";
    ui.dialog.showModal();

    return new Promise((resolve) => {
      ui.dialog.addEventListener("close", () => resolve(ui.dialog.returnValue === "confirm"), {
        once: true,
      });
    });
  }

  async function removeEpisode(id) {
    const episode = state.episodes.find((item) => item.id === id);
    const confirmed = await confirmRemoval(episode ? episodeTitle(episode) : "episode");
    if (!confirmed) return;

    try {
      await request(`/api/episodes/${encodeURIComponent(id)}`, { method: "DELETE" });
      state.episodes = state.episodes.filter((episode) => episode.id !== id);
      render();
      schedulePoll(1000);
      toast("Episode removed.");
    } catch (error) {
      toast(error.message || "Couldn't remove that episode.", "error");
    }
  }

  async function retryEpisode(id) {
    try {
      const episode = await request(`/api/episodes/${encodeURIComponent(id)}/retry`, {
        method: "POST",
      });
      state.episodes = state.episodes.map((item) => (item.id === episode.id ? episode : item));
      render();
      schedulePoll(1000);
      toast("Retrying episode.");
    } catch (error) {
      toast(error.message || "Couldn't retry that episode.", "error");
    }
  }

  ui.form.addEventListener("submit", async (event) => {
    event.preventDefault();
    const url = ui.input.value.trim();
    if (!url) {
      ui.input.focus();
      return;
    }

    setAdding(true);
    try {
      const episode = await request("/api/episodes", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ url }),
      });
      state.episodes = [episode, ...state.episodes.filter((item) => item.id !== episode.id)];
      render();
      schedulePoll(1000);
      ui.input.value = "";
      toast("Episode added. Downloading now.");
      ui.input.focus();
    } catch (error) {
      toast(error.message || "Couldn't add that video.", "error");
    } finally {
      setAdding(false);
    }
  });

  ui.copyFeed.addEventListener("click", async () => {
    if (!state.feedUrl) return;
    try {
      await copyText(state.feedUrl);
      flashCopied();
      toast("Feed URL copied to clipboard.");
    } catch {
      toast("Couldn't copy automatically. Select the URL and copy it.", "error");
    }
  });

  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) {
      window.clearTimeout(pollTimer);
      load({ silent: true });
    }
  });

  load();
})();
