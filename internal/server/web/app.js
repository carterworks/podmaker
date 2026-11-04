(() => {
  "use strict";

  const ui = {
    form: document.getElementById("add-form"),
    input: document.getElementById("video-url"),
    addButton: document.getElementById("add-button"),
    addLabel: document.getElementById("add-button-label"),
    addTarget: document.getElementById("add-target"),
    feedTabs: document.getElementById("feed-tabs"),
    feedTabTemplate: document.getElementById("feed-tab-template"),
    newFeed: document.getElementById("new-feed"),
    editFeed: document.getElementById("edit-feed"),
    feedHeading: document.getElementById("feed-heading"),
    feedDescription: document.getElementById("feed-description"),
    feedArt: document.getElementById("feed-art"),
    feedArtImage: document.getElementById("feed-art-image"),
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
    feedDialog: document.getElementById("feed-dialog"),
    feedForm: document.getElementById("feed-form"),
    feedDialogTitle: document.getElementById("feed-dialog-title"),
    feedDialogSubtitle: document.getElementById("feed-dialog-subtitle"),
    feedTitleInput: document.getElementById("feed-title-input"),
    feedDescriptionInput: document.getElementById("feed-description-input"),
    feedArtwork: document.getElementById("feed-artwork"),
    artworkPreview: document.getElementById("artwork-preview"),
    artworkPreviewImage: document.getElementById("artwork-preview-image"),
    artworkHint: document.getElementById("artwork-hint"),
    clearArtwork: document.getElementById("clear-artwork"),
    feedFormError: document.getElementById("feed-form-error"),
    saveFeed: document.getElementById("save-feed"),
    saveFeedLabel: document.getElementById("save-feed-label"),
    cancelFeed: document.getElementById("cancel-feed"),
  };

  const statusLabels = {
    queued: "Queued",
    working: "Processing",
    ready: "Ready",
    failed: "Failed",
  };

  const defaultArtworkHint = "JPG or PNG up to 5 MB. Square, 1400 × 1400 works best.";
  const dateThisYear = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric" });
  const dateWithYear = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", year: "numeric" });

  let state = { feeds: [], episodes: [] };
  let activeFeedID = readActiveFeed();
  let pendingShare = readShareParams();
  let pollTimer = null;
  let copyLabelTimer = null;
  let loading = false;
  let adding = false;
  let feedDialogMode = "create";
  let editingFeedID = "";
  let savingFeed = false;
  let removeArtwork = false;
  let previewObjectURL = "";

  function readActiveFeed() {
    try {
      return window.localStorage.getItem("podmaker.activeFeed") || "";
    } catch {
      return "";
    }
  }

  function readShareParams() {
    const params = new URLSearchParams(window.location.search);
    const url = (params.get("url") || "").trim();
    const feedName = (params.get("feed") || "").trim();
    if (!url && !feedName) return null;
    return { url, feedName };
  }

  function clearShareParams() {
    const params = new URLSearchParams(window.location.search);
    params.delete("url");
    params.delete("feed");
    const search = params.toString();
    const next = window.location.pathname + (search ? `?${search}` : "") + window.location.hash;
    window.history.replaceState(null, "", next);
  }

  function findFeed(name) {
    return (
      state.feeds.find((feed) => feed.id === name) ||
      state.feeds.find((feed) => (feed.title || "").trim().toLowerCase() === name.toLowerCase()) ||
      null
    );
  }

  function isWebURL(value) {
    try {
      const parsed = new URL(value);
      return parsed.protocol === "http:" || parsed.protocol === "https:";
    } catch {
      return false;
    }
  }

  function applyShareParams() {
    if (!pendingShare) return;
    const share = pendingShare;
    pendingShare = null;
    clearShareParams();

    const feed = share.feedName ? findFeed(share.feedName) : null;
    if (feed) setActiveFeed(feed.id);

    if (share.url) {
      if (!isWebURL(share.url)) {
        toast("The shared link isn't a web URL.", "error");
        return;
      }
      ui.input.value = share.url;
    }

    if (share.feedName && !feed) {
      toast(`No feed named “${share.feedName}”. Pick a feed before adding.`, "error");
      return;
    }
    if (share.url) {
      const target = activeFeed();
      toast(target ? `Ready to add to ${target.title}. Press Add episode.` : "Link ready. Create a feed first.");
    }
  }

  function writeActiveFeed(id) {
    try {
      if (id) {
        window.localStorage.setItem("podmaker.activeFeed", id);
      } else {
        window.localStorage.removeItem("podmaker.activeFeed");
      }
    } catch {
      // Storage can be unavailable in private browsing; selection just won't persist.
    }
  }

  async function request(path, options = {}) {
    const method = (options.method || "GET").toUpperCase();
    const headers = new Headers(options.headers || {});
    if (method !== "GET" && method !== "HEAD") {
      headers.set("X-PodMaker", "1");
    }
    const response = await fetch(path, { credentials: "same-origin", ...options, method, headers });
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
      state = {
        feeds: Array.isArray(data.feeds) ? data.feeds : [],
        episodes: Array.isArray(data.episodes) ? data.episodes : [],
      };
      ensureActiveFeed();
      render();
      applyShareParams();
    } catch {
      if (!silent) {
        ui.feedHeading.textContent = "Feed unavailable";
        ui.feedDescription.textContent = "PodMaker can't reach the server right now.";
        ui.feedUrl.textContent = "Unavailable";
        ui.copyFeed.disabled = true;
        ui.libraryMeta.textContent = "Server offline";
        toast("Can't reach the server. Retrying…", "error");
      }
    } finally {
      loading = false;
      schedulePoll();
    }
  }

  function ensureActiveFeed() {
    if (!state.feeds.some((feed) => feed.id === activeFeedID)) {
      activeFeedID = state.feeds.length > 0 ? state.feeds[0].id : "";
      writeActiveFeed(activeFeedID);
    }
  }

  function activeFeed() {
    return state.feeds.find((feed) => feed.id === activeFeedID) || null;
  }

  function render() {
    ensureActiveFeed();
    renderFeedTabs();
    renderFeedCard();
    renderLibrary();
  }

  function renderFeedTabs() {
    const existing = new Map(
      Array.from(ui.feedTabs.children).map((node) => [node.dataset.feedId, node])
    );
    const seen = new Set();

    for (const feed of state.feeds) {
      seen.add(feed.id);
      let node = existing.get(feed.id);
      if (!node) {
        node = ui.feedTabTemplate.content.firstElementChild.cloneNode(true);
        node.dataset.feedId = feed.id;
        node.addEventListener("click", () => setActiveFeed(feed.id));
        node.querySelector(".feed-tab__image").addEventListener("error", (event) => {
          node.dataset.imageFailed = event.currentTarget.src;
          node.classList.remove("has-image");
        });
      }

      node.classList.toggle("is-active", feed.id === activeFeedID);
      if (feed.id === activeFeedID) {
        node.setAttribute("aria-current", "page");
      } else {
        node.removeAttribute("aria-current");
      }
      node.querySelector(".feed-tab__title").textContent = feed.title || "Untitled feed";
      const count = feed.episodeCount || 0;
      const countElement = node.querySelector(".feed-tab__count");
      countElement.textContent = String(count);
      countElement.hidden = count === 0;
      applyImage(node, node.querySelector(".feed-tab__image"), feed.imageUrl);
      ui.feedTabs.append(node);
    }

    for (const [id, node] of existing) {
      if (!seen.has(id)) node.remove();
    }
  }

  function setActiveFeed(id) {
    if (!id || id === activeFeedID) return;
    activeFeedID = id;
    writeActiveFeed(id);
    render();
  }

  function renderFeedCard() {
    const feed = activeFeed();
    ui.editFeed.disabled = !feed;

    if (!feed) {
      ui.feedHeading.textContent = "No feeds yet";
      ui.feedDescription.textContent = "Create a feed to start collecting episodes.";
      ui.feedUrl.textContent = "—";
      ui.feedUrl.removeAttribute("title");
      ui.copyFeed.disabled = true;
      ui.addTarget.textContent = "your feed";
      applyImage(ui.feedArt, ui.feedArtImage, "");
      return;
    }

    ui.feedHeading.textContent = feed.title || "Untitled feed";
    ui.feedDescription.textContent = feed.description || "A private podcast feed, served from this server.";
    ui.feedUrl.textContent = feed.feedUrl || "Feed unavailable";
    ui.feedUrl.title = feed.feedUrl || "";
    ui.copyFeed.disabled = !feed.feedUrl;
    ui.addTarget.textContent = feed.title || "this feed";
    applyImage(ui.feedArt, ui.feedArtImage, feed.imageUrl);
  }

  function renderLibrary() {
    const feed = activeFeed();
    const episodes = feed ? state.episodes.filter((episode) => episode.feedId === feed.id) : [];
    ui.episodeCount.textContent = String(episodes.length);
    ui.libraryMeta.textContent = summarize(episodes, feed);
    renderEpisodes(episodes);
    ui.emptyState.hidden = episodes.length > 0;
    ui.episodeList.hidden = episodes.length === 0;
  }

  function summarize(episodes, feed) {
    if (!feed) return "No feeds yet";

    const parts = [feed.title];
    if (episodes.length === 0) {
      parts.push("No episodes yet");
      return parts.join(" · ");
    }

    const ready = episodes.filter((episode) => episode.status === "ready");
    const active = episodes.filter((episode) => episode.status === "queued" || episode.status === "working").length;
    const failed = episodes.filter((episode) => episode.status === "failed").length;

    if (ready.length > 0) {
      parts.push(`${ready.length} ready`);
      const bytes = ready.reduce((total, episode) => total + (episode.sizeBytes || 0), 0);
      if (bytes > 0) parts.push(formatBytes(bytes));
    }
    if (active > 0) parts.push(`${active} in progress`);
    if (failed > 0) parts.push(`${failed} failed`);

    return parts.join(" · ");
  }

  function applyImage(container, image, url) {
    if (!url) {
      container.classList.remove("has-image");
      image.removeAttribute("src");
      delete container.dataset.imageFailed;
      return;
    }
    const absolute = new URL(url, window.location.origin).href;
    if (container.dataset.imageFailed === absolute) {
      container.classList.remove("has-image");
      return;
    }
    if (image.src !== absolute) image.src = absolute;
    container.classList.add("has-image");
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

  function adjustFeedCount(feedID, delta) {
    const feed = state.feeds.find((item) => item.id === feedID);
    if (feed) feed.episodeCount = Math.max(0, (feed.episodeCount || 0) + delta);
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

  function setAdding(value) {
    adding = value;
    ui.addButton.disabled = value;
    ui.addLabel.textContent = value ? "Adding…" : "Add episode";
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
      state.episodes = state.episodes.filter((item) => item.id !== id);
      if (episode) adjustFeedCount(episode.feedId, -1);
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
    if (adding) return;

    const feed = activeFeed();
    if (!feed) {
      toast("Create a feed first.", "error");
      openFeedDialog("create");
      return;
    }
    const url = ui.input.value.trim();
    if (!url) {
      ui.input.focus();
      return;
    }

    const targetFeedID = feed.id;
    const targetFeedTitle = feed.title;
    setAdding(true);
    try {
      const episode = await request("/api/episodes", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ url, feedId: targetFeedID }),
      });
      state.episodes = [episode, ...state.episodes.filter((item) => item.id !== episode.id)];
      adjustFeedCount(targetFeedID, 1);
      render();
      schedulePoll(1000);
      ui.input.value = "";
      toast(`Episode added to ${targetFeedTitle}.`);
      ui.input.focus();
    } catch (error) {
      toast(error.message || "Couldn't add that video.", "error");
    } finally {
      setAdding(false);
    }
  });

  ui.copyFeed.addEventListener("click", async () => {
    const feed = activeFeed();
    if (!feed || !feed.feedUrl) return;
    try {
      await copyText(feed.feedUrl);
      flashCopied();
      toast("Feed URL copied to clipboard.");
    } catch {
      toast("Couldn't copy automatically. Select the URL and copy it.", "error");
    }
  });

  ui.newFeed.addEventListener("click", () => openFeedDialog("create"));
  ui.editFeed.addEventListener("click", () => openFeedDialog("edit"));

  ui.feedArtImage.addEventListener("error", () => {
    ui.feedArt.dataset.imageFailed = ui.feedArtImage.src;
    ui.feedArt.classList.remove("has-image");
  });

  ui.artworkPreviewImage.addEventListener("error", () => {
    ui.artworkPreview.classList.remove("has-image");
  });

  function revokePreviewURL() {
    if (previewObjectURL) {
      URL.revokeObjectURL(previewObjectURL);
      previewObjectURL = "";
    }
  }

  function setArtworkPreview(url) {
    revokePreviewURL();
    if (!url) {
      ui.artworkPreview.classList.remove("has-image");
      ui.artworkPreviewImage.removeAttribute("src");
      return;
    }
    ui.artworkPreviewImage.src = new URL(url, window.location.origin).href;
    ui.artworkPreview.classList.add("has-image");
  }

  function openFeedDialog(mode) {
    const feed = activeFeed();
    if (mode === "edit" && !feed) return;

    feedDialogMode = mode;
    editingFeedID = feed ? feed.id : "";
    removeArtwork = false;
    savingFeed = false;
    ui.feedForm.reset();
    ui.feedFormError.hidden = true;
    ui.feedFormError.textContent = "";
    ui.saveFeed.disabled = false;
    ui.saveFeedLabel.textContent = mode === "create" ? "Create feed" : "Save changes";
    ui.feedDialogTitle.textContent = mode === "create" ? "New feed" : "Edit feed";
    ui.feedDialogSubtitle.textContent =
      mode === "create"
        ? "Give your new feed a name and a little context."
        : "Update how this feed appears in your podcast app.";
    ui.clearArtwork.hidden = true;
    ui.artworkHint.textContent = defaultArtworkHint;
    setArtworkPreview("");

    if (mode === "edit") {
      ui.feedTitleInput.value = feed.title || "";
      ui.feedDescriptionInput.value = feed.description || "";
      if (feed.artworkUrl) {
        setArtworkPreview(feed.artworkUrl);
        ui.clearArtwork.hidden = false;
        ui.artworkHint.textContent = "Current artwork. Choose a new image to replace it.";
      } else {
        ui.artworkHint.textContent = "No custom artwork yet — episode artwork will be used.";
      }
    }

    ui.feedDialog.showModal();
    ui.feedTitleInput.focus();
  }

  function showFeedError(message) {
    ui.feedFormError.textContent = message;
    ui.feedFormError.hidden = false;
  }

  function setSavingFeed(value) {
    savingFeed = value;
    ui.saveFeed.disabled = value;
    ui.saveFeedLabel.textContent = value
      ? "Saving…"
      : feedDialogMode === "create"
        ? "Create feed"
        : "Save changes";
  }

  ui.feedArtwork.addEventListener("change", () => {
    const file = ui.feedArtwork.files && ui.feedArtwork.files[0];
    if (!file) return;
    if (file.size > 5 * 1024 * 1024) {
      showFeedError("Artwork must be 5 MB or smaller.");
      ui.feedArtwork.value = "";
      return;
    }
    if (file.type && file.type !== "image/jpeg" && file.type !== "image/png") {
      showFeedError("Artwork must be a JPEG or PNG image.");
      ui.feedArtwork.value = "";
      return;
    }

    ui.feedFormError.hidden = true;
    revokePreviewURL();
    previewObjectURL = URL.createObjectURL(file);
    ui.artworkPreviewImage.src = previewObjectURL;
    ui.artworkPreview.classList.add("has-image");
    removeArtwork = false;
    ui.clearArtwork.hidden = true;
    ui.artworkHint.textContent = `${file.name} · ${formatBytes(file.size)}. It will be used when you save.`;
  });

  ui.clearArtwork.addEventListener("click", () => {
    removeArtwork = true;
    revokePreviewURL();
    ui.feedArtwork.value = "";
    setArtworkPreview("");
    ui.clearArtwork.hidden = true;
    ui.artworkHint.textContent = "Artwork will be removed when you save.";
  });

  ui.cancelFeed.addEventListener("click", () => {
    ui.feedDialog.close();
  });

  ui.feedDialog.addEventListener("click", (event) => {
    if (event.target === ui.feedDialog) ui.feedDialog.close();
  });

  ui.feedDialog.addEventListener("close", () => {
    revokePreviewURL();
  });

  ui.feedForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (savingFeed) return;

    const title = ui.feedTitleInput.value.trim();
    if (!title) {
      showFeedError("A title is required.");
      ui.feedTitleInput.focus();
      return;
    }

    const data = new FormData();
    data.append("title", title);
    data.append("description", ui.feedDescriptionInput.value.trim());
    const file = ui.feedArtwork.files && ui.feedArtwork.files[0];
    if (file) data.append("artwork", file);
    if (removeArtwork) data.append("removeArtwork", "true");

    setSavingFeed(true);
    ui.feedFormError.hidden = true;
    try {
      const path =
        feedDialogMode === "create"
          ? "/api/feeds"
          : `/api/feeds/${encodeURIComponent(editingFeedID)}`;
      const feed = await request(path, {
        method: feedDialogMode === "create" ? "POST" : "PUT",
        body: data,
      });

      if (feedDialogMode === "create") {
        state.feeds.push(feed);
        activeFeedID = feed.id;
        writeActiveFeed(feed.id);
        toast(`Feed “${feed.title}” created.`);
      } else {
        state.feeds = state.feeds.map((item) => (item.id === feed.id ? feed : item));
        toast("Feed details saved.");
      }

      ui.feedDialog.close();
      render();
    } catch (error) {
      showFeedError(error.message || "Couldn't save this feed.");
    } finally {
      setSavingFeed(false);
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
