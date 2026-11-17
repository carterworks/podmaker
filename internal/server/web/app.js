(() => {
  "use strict";

  const $ = (id) => document.getElementById(id);
  const ui = {
    form: $("add-form"),
    input: $("add-input"),
    titleRow: $("add-title-row"),
    titleInput: $("add-title"),
    kindGroup: $("add-kind"),
    summary: $("add-summary"),
    voiceChip: $("add-voice"),
    voiceChipLabel: $("add-voice-label"),
    addButton: $("add-button"),
    addLabel: $("add-button-label"),
    addTarget: $("add-target"),
    feedTabs: $("feed-tabs"),
    feedTabTemplate: $("feed-tab-template"),
    newFeed: $("new-feed"),
    editFeed: $("edit-feed"),
    feedHeading: $("feed-heading"),
    feedDescription: $("feed-description"),
    feedArt: $("feed-art"),
    feedArtImage: $("feed-art-image"),
    feedUrl: $("feed-url"),
    copyFeed: $("copy-feed"),
    copyLabel: $("copy-feed-label"),
    episodeList: $("episode-list"),
    episodeCount: $("episode-count"),
    libraryMeta: $("library-meta"),
    emptyState: $("empty-state"),
    template: $("episode-template"),
    toasts: $("toasts"),
    dialog: $("confirm-dialog"),
    dialogTitle: $("confirm-title"),
    feedDialog: $("feed-dialog"),
    feedForm: $("feed-form"),
    feedDialogTitle: $("feed-dialog-title"),
    feedDialogSubtitle: $("feed-dialog-subtitle"),
    feedTitleInput: $("feed-title-input"),
    feedDescriptionInput: $("feed-description-input"),
    feedArtwork: $("feed-artwork"),
    artworkPreview: $("artwork-preview"),
    artworkPreviewImage: $("artwork-preview-image"),
    artworkHint: $("artwork-hint"),
    clearArtwork: $("clear-artwork"),
    feedFormError: $("feed-form-error"),
    saveFeed: $("save-feed"),
    saveFeedLabel: $("save-feed-label"),
    cancelFeed: $("cancel-feed"),
    narrationFields: $("narration-fields"),
    narrationOff: $("narration-off"),
    narrationControls: $("narration-controls"),
    engineRow: $("engine-row"),
    engineField: $("engine-field"),
    modelField: $("model-field"),
    engine: $("narration-engine"),
    model: $("narration-model"),
    price: $("narration-price"),
    voice: $("narration-voice"),
    preview: $("narration-preview"),
    speed: $("narration-speed"),
    speedValue: $("narration-speed-value"),
    intro: $("narration-intro"),
    outro: $("narration-outro"),
    templatePreview: $("template-preview"),
    voiceDialog: $("voice-dialog"),
    overrideVoice: $("override-voice"),
    overridePreview: $("override-preview"),
    overrideSpeed: $("override-speed"),
    overrideSpeedValue: $("override-speed-value"),
    overrideReset: $("override-reset"),
    player: $("player"),
    audio: $("player-audio"),
    playerArt: $("player-art"),
    playerTitle: $("player-title"),
    playerSubtitle: $("player-subtitle"),
    playerToggle: $("player-toggle"),
    playerBack: $("player-back"),
    playerForward: $("player-forward"),
    playerSeek: $("player-seek"),
    playerElapsed: $("player-elapsed"),
    playerRemaining: $("player-remaining"),
    playerSpeed: $("player-speed"),
    playerChapters: $("player-chapters"),
    playerChapterList: $("player-chapter-list"),
    playerClose: $("player-close"),
  };

  const statusLabels = { queued: "Queued", working: "Processing", ready: "Ready", failed: "Failed" };
  const videoHosts = [
    "youtube.com", "youtu.be", "vimeo.com", "soundcloud.com", "twitch.tv", "dailymotion.com",
    "bandcamp.com", "tiktok.com", "rumble.com", "bilibili.com", "nebula.tv",
  ];
  const kokoroLanguages = {
    a: "American English", b: "British English", e: "Spanish", f: "French", h: "Hindi",
    i: "Italian", j: "Japanese", p: "Portuguese", z: "Mandarin",
  };
  const sampleArticle = {
    title: "How to Do Great Work",
    author: "Paul Graham",
    site: "paulgraham.com",
    date: "July 1, 2023",
  };
  const playbackRates = [0.8, 1, 1.2, 1.5, 1.75, 2];
  const wordsPerMinute = 165;

  const defaultArtworkHint = "JPG or PNG up to 5 MB. Square, 1400 × 1400 works best.";
  const dateThisYear = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric" });
  const dateWithYear = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", year: "numeric" });
  const money = new Intl.NumberFormat(undefined, { style: "currency", currency: "USD", maximumFractionDigits: 2 });

  let state = { feeds: [], episodes: [], engines: [] };
  let activeFeedID = readStorage("podmaker.activeFeed");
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
  let kindChoice = "";
  let override = null;
  let lastTemplateField = ui.intro;
  const modelCache = new Map();

  function readStorage(key) {
    try {
      return window.localStorage.getItem(key) || "";
    } catch {
      return "";
    }
  }

  // Storage can be unavailable in private browsing; settings just won't persist.
  function writeStorage(key, value) {
    try {
      if (value) {
        window.localStorage.setItem(key, value);
      } else {
        window.localStorage.removeItem(key);
      }
    } catch {}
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
      renderComposer();
    }

    if (share.feedName && !feed) {
      toast(`No feed named “${share.feedName}”. Pick a feed before adding.`, "error");
      return;
    }
    if (share.url) {
      const target = activeFeed();
      toast(target ? `Ready to add to ${target.title}. Press ${ui.addLabel.textContent}.` : "Link ready. Create a feed first.");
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
    const type = response.headers.get("Content-Type") || "";
    return type.includes("json") ? response.json() : response.blob();
  }

  async function load({ silent = false } = {}) {
    if (loading) return;
    loading = true;
    try {
      const data = await request("/api/state");
      state = {
        feeds: Array.isArray(data.feeds) ? data.feeds : [],
        episodes: Array.isArray(data.episodes) ? data.episodes : [],
        engines: Array.isArray(data.engines) ? data.engines : [],
      };
      ensureActiveFeed();
      render();
      applyShareParams();
      player.restore();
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
      writeStorage("podmaker.activeFeed", activeFeedID);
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
    renderComposer();
  }

  function renderFeedTabs() {
    const existing = new Map(Array.from(ui.feedTabs.children).map((node) => [node.dataset.feedId, node]));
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
    override = null;
    writeStorage("podmaker.activeFeed", id);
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

  /* Composer */

  function classify(raw) {
    const value = raw.trim();
    if (!value) return { mode: "empty" };
    if (!/\s/.test(value) && isWebURL(value)) {
      const host = new URL(value).hostname.toLowerCase().replace(/^(www|m|music)\./, "");
      const video = videoHosts.some((known) => host === known || host.endsWith(`.${known}`));
      return { mode: "url", host, video };
    }
    return { mode: "text", words: value.split(/\s+/).length };
  }

  function narrationFor(feed) {
    const base = feed ? feed.narration : null;
    if (!base || !base.engine) return null;
    return { ...base, ...(override || {}) };
  }

  function renderComposer() {
    const input = classify(ui.input.value);
    const narration = narrationFor(activeFeed());
    const kind = input.mode === "text" ? "article" : kindChoice || (input.video ? "video" : "article");
    const narrating = input.mode === "text" || (input.mode === "url" && kind === "article");

    ui.form.dataset.mode = input.mode;
    ui.titleRow.hidden = input.mode !== "text";
    for (const button of ui.kindGroup.querySelectorAll("button")) {
      button.setAttribute("aria-checked", String(input.mode === "url" && button.dataset.kind === kind));
    }

    ui.voiceChip.hidden = !narrating || !narration;
    if (narration) {
      ui.voiceChipLabel.textContent = `${describeVoice(narration.voice).name} · ${formatRate(narration.speed)}`;
      ui.voiceChip.classList.toggle("is-custom", Boolean(override));
      ui.voiceChip.title = override ? "Custom voice for this article" : "Feed's default voice. Change it for this article.";
    }

    let summary = "";
    if (narrating && !narration) {
      summary = "Narration is off on this server.";
    } else if (input.mode === "text") {
      const minutes = Math.max(1, Math.round(input.words / (wordsPerMinute * narration.speed)));
      summary = `${input.words.toLocaleString()} words · about ${minutes} min`;
    } else if (input.mode === "url") {
      summary = input.host;
    }
    ui.summary.textContent = summary;

    if (!adding) {
      ui.addLabel.textContent =
        input.mode === "text" ? "Narrate text" : input.mode === "url" ? (kind === "video" ? "Add video" : "Narrate article") : "Add episode";
    }
    ui.addButton.disabled = adding || (narrating && !narration);
    autosize();
  }

  // Older Safari and Firefox lack field-sizing, so the box is grown by hand.
  function autosize() {
    ui.input.style.height = "auto";
    ui.input.style.height = `${Math.min(ui.input.scrollHeight, 260)}px`;
  }

  ui.input.addEventListener("input", () => {
    if (!ui.input.value.trim()) kindChoice = "";
    renderComposer();
  });

  ui.input.addEventListener("keydown", (event) => {
    if (event.key !== "Enter" || event.isComposing) return;
    const mode = classify(ui.input.value).mode;
    if (event.metaKey || event.ctrlKey || mode === "url" || mode === "empty") {
      event.preventDefault();
      if (mode !== "empty") ui.form.requestSubmit();
    }
  });

  ui.kindGroup.addEventListener("click", (event) => {
    const button = event.target.closest("button[data-kind]");
    if (!button) return;
    kindChoice = button.dataset.kind;
    renderComposer();
  });

  ui.kindGroup.addEventListener("keydown", (event) => {
    if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
    event.preventDefault();
    const current = ui.kindGroup.querySelector('[aria-checked="true"]');
    kindChoice = current && current.dataset.kind === "video" ? "article" : "video";
    renderComposer();
    ui.kindGroup.querySelector('[aria-checked="true"]').focus();
  });

  function setAdding(value) {
    adding = value;
    if (value) ui.addLabel.textContent = "Adding…";
    renderComposer();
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
    const input = classify(ui.input.value);
    if (input.mode === "empty") {
      ui.input.focus();
      return;
    }

    const body = { feedId: feed.id };
    const kind = input.mode === "text" ? "article" : kindChoice || (input.video ? "video" : "article");
    if (input.mode === "text") {
      body.text = ui.input.value;
      body.title = ui.titleInput.value.trim();
    } else {
      body.kind = kind;
      body.url = ui.input.value.trim();
    }
    if (kind === "article" && override) body.narration = override;

    setAdding(true);
    try {
      const episode = await request("/api/episodes", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      state.episodes = [episode, ...state.episodes.filter((item) => item.id !== episode.id)];
      adjustFeedCount(feed.id, 1);
      ui.input.value = "";
      ui.titleInput.value = "";
      kindChoice = "";
      override = null;
      render();
      schedulePoll(1000);
      toast(kind === "article" ? `Article queued for ${feed.title}.` : `Episode added to ${feed.title}.`);
      ui.input.focus();
    } catch (error) {
      toast(error.message || "Couldn't add that.", "error");
    } finally {
      setAdding(false);
    }
  });

  /* Voices */

  function describeVoice(id) {
    const match = /^([a-z])([fm])_([a-z0-9]+)$/i.exec(id || "");
    if (match && kokoroLanguages[match[1].toLowerCase()]) {
      return {
        name: capitalize(match[3]),
        detail: match[2].toLowerCase() === "f" ? "female" : "male",
        group: kokoroLanguages[match[1].toLowerCase()],
      };
    }
    const name = (id || "Voice").split(":")[0].replace(/[_-]+/g, " ");
    return { name: capitalize(name), detail: "", group: "" };
  }

  function capitalize(text) {
    return text.replace(/\b\p{L}/gu, (letter) => letter.toUpperCase());
  }

  function fillVoices(select, voices, selected) {
    select.replaceChildren();
    const groups = new Map();
    for (const id of voices) {
      const voice = describeVoice(id);
      const option = new Option(voice.detail ? `${voice.name} (${voice.detail})` : voice.name, id);
      if (!voice.group) {
        select.append(option);
        continue;
      }
      if (!groups.has(voice.group)) {
        const group = document.createElement("optgroup");
        group.label = voice.group;
        groups.set(voice.group, group);
      }
      groups.get(voice.group).append(option);
    }
    // English first: that is what articles are usually written in.
    const ordered = [...groups.entries()].sort(([a], [b]) => (b.includes("English") ? 1 : 0) - (a.includes("English") ? 1 : 0));
    for (const [, group] of ordered) select.append(group);
    if (selected && voices.includes(selected)) select.value = selected;
  }

  function loadModels(engineID) {
    if (!modelCache.has(engineID)) {
      const pending = request(`/api/engines/${encodeURIComponent(engineID)}/models`).catch((error) => {
        modelCache.delete(engineID);
        throw error;
      });
      modelCache.set(engineID, pending);
    }
    return modelCache.get(engineID);
  }

  function engine(id) {
    return state.engines.find((item) => item.id === id) || null;
  }

  const sample = {
    audio: new Audio(),
    button: null,
    url: "",

    stop() {
      this.audio.pause();
      if (this.button) this.button.classList.remove("is-playing", "is-loading");
      if (this.url) URL.revokeObjectURL(this.url);
      this.button = null;
      this.url = "";
    },

    async play(button, params) {
      const again = this.button === button && button.classList.contains("is-playing");
      this.stop();
      if (again) return;
      this.button = button;
      button.classList.add("is-loading");
      player.pause();
      try {
        const blob = await request("/api/narration/preview", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(params),
        });
        if (this.button !== button) return;
        this.url = URL.createObjectURL(blob);
        this.audio.src = this.url;
        await this.audio.play();
        button.classList.remove("is-loading");
        button.classList.add("is-playing");
      } catch (error) {
        if (this.button === button) this.stop();
        toast(error.message || "Couldn't play that voice.", "error");
      }
    },
  };
  sample.audio.addEventListener("ended", () => sample.stop());

  /* Narration settings in the feed dialog */

  async function setupNarration(narration) {
    const enabled = state.engines.length > 0;
    ui.narrationOff.hidden = enabled;
    ui.narrationControls.hidden = !enabled;
    ui.narrationFields.disabled = !enabled;
    if (!enabled) return;

    ui.engine.replaceChildren(...state.engines.map((item) => new Option(item.name, item.id)));
    ui.engineField.hidden = state.engines.length < 2;
    ui.engine.value = engine(narration.engine) ? narration.engine : state.engines[0].id;
    ui.speed.value = String(narration.speed || 1);
    ui.intro.value = narration.intro || "";
    ui.outro.value = narration.outro || "";
    renderSpeed(ui.speed, ui.speedValue);
    renderTemplatePreview();
    await fillModels(narration.model, narration.voice);
  }

  async function fillModels(model, voice) {
    const engineID = ui.engine.value;
    ui.model.disabled = true;
    ui.voice.disabled = true;
    ui.model.replaceChildren(new Option("Loading voices…", ""));
    ui.voice.replaceChildren(new Option("Loading voices…", ""));
    ui.price.textContent = "";
    try {
      const models = await loadModels(engineID);
      if (ui.engine.value !== engineID) return;
      ui.model.replaceChildren(...models.map((item) => new Option(item.name || item.id, item.id)));
      const current = engine(engineID);
      ui.model.value = models.some((item) => item.id === model) ? model : current.defaultModel;
      if (!ui.model.value && models.length > 0) ui.model.value = models[0].id;
      ui.model.disabled = false;
      ui.modelField.hidden = models.length < 2;
      ui.engineRow.hidden = ui.engineField.hidden && ui.modelField.hidden;
      fillModelVoices(voice);
    } catch (error) {
      ui.model.replaceChildren(new Option(model || "Unavailable", model || ""));
      ui.voice.replaceChildren(new Option(voice || "Unavailable", voice || ""));
      ui.price.textContent = error.message || "Couldn't load voices from this engine.";
    }
  }

  async function fillModelVoices(voice) {
    const models = await loadModels(ui.engine.value);
    const model = models.find((item) => item.id === ui.model.value);
    const current = engine(ui.engine.value);
    const voices = model ? model.voices : [];
    fillVoices(ui.voice, voices, voices.includes(voice) ? voice : current.defaultVoice);
    if (!ui.voice.value && voices.length > 0) ui.voice.value = voices[0];
    ui.voice.disabled = voices.length === 0;
    ui.price.textContent = priceHint(model, current);
  }

  function priceHint(model, current) {
    if (!model) return "";
    if (model.pricePerMillionChars > 0) {
      const article = (model.pricePerMillionChars * 30000) / 1e6;
      return `${money.format(model.pricePerMillionChars)} per million characters · about ${article < 0.01 ? "under 1¢" : money.format(article)} for a 5,000-word article`;
    }
    if (current.concurrency === 1) return "Runs on this server: free, and about as fast as the audio plays.";
    return "Priced by audio length; see the provider for current rates.";
  }

  function renderSpeed(input, output) {
    output.textContent = `${Number(input.value).toFixed(2)}×`;
  }

  function formatRate(rate) {
    return `${Number(rate || 1).toFixed(2).replace(/\.?0+$/, "")}×`;
  }

  // Mirrors Render in internal/narrate/script.go.
  function renderTemplate(template, vars) {
    const fill = (text) => text.replace(/\{(\w+)\}/g, (match, name) => (name in vars ? vars[name] : match));
    let out = "";
    let rest = template;
    for (;;) {
      const open = rest.indexOf("[");
      const close = open < 0 ? -1 : rest.indexOf("]", open);
      if (close < 0) break;
      out += fill(rest.slice(0, open));
      const optional = rest.slice(open + 1, close);
      const complete = [...optional.matchAll(/\{(\w+)\}/g)].every(
        ([, name]) => !(name in vars) || vars[name].trim() !== ""
      );
      if (complete) out += fill(optional);
      rest = rest.slice(close + 1);
    }
    return (out + fill(rest)).split(/\s+/).filter(Boolean).join(" ");
  }

  function renderTemplatePreview() {
    const vars = { ...sampleArticle, feed: ui.feedTitleInput.value.trim() || "your feed" };
    const intro = renderTemplate(ui.intro.value, vars);
    const outro = renderTemplate(ui.outro.value, vars);
    ui.templatePreview.textContent = `“${intro || "…"}” … the article … “${outro || "…"}”`;
  }

  ui.engine.addEventListener("change", () => fillModels("", ""));
  ui.model.addEventListener("change", () => fillModelVoices(ui.voice.value));
  ui.speed.addEventListener("input", () => renderSpeed(ui.speed, ui.speedValue));
  for (const field of [ui.intro, ui.outro]) {
    field.addEventListener("input", renderTemplatePreview);
    field.addEventListener("focus", () => {
      lastTemplateField = field;
    });
  }
  ui.feedTitleInput.addEventListener("input", renderTemplatePreview);

  ui.narrationFields.addEventListener("click", (event) => {
    const token = event.target.closest(".token");
    if (!token) return;
    const field = lastTemplateField;
    const start = field.selectionStart ?? field.value.length;
    const end = field.selectionEnd ?? field.value.length;
    field.setRangeText(token.dataset.token, start, end, "end");
    field.focus();
    renderTemplatePreview();
  });

  ui.preview.addEventListener("click", () => {
    sample.play(ui.preview, {
      engine: ui.engine.value,
      model: ui.model.value,
      voice: ui.voice.value,
      speed: Number(ui.speed.value),
    });
  });

  /* Voice override for a single article */

  ui.voiceChip.addEventListener("click", async () => {
    const narration = narrationFor(activeFeed());
    if (!narration) return;
    ui.overrideSpeed.value = String(narration.speed);
    renderSpeed(ui.overrideSpeed, ui.overrideSpeedValue);
    ui.overrideVoice.replaceChildren(new Option(describeVoice(narration.voice).name, narration.voice));
    ui.voiceDialog.showModal();
    try {
      const models = await loadModels(narration.engine);
      const model = models.find((item) => item.id === narration.model);
      if (model) fillVoices(ui.overrideVoice, model.voices, narration.voice);
    } catch (error) {
      toast(error.message || "Couldn't load voices.", "error");
    }
  });

  ui.overrideSpeed.addEventListener("input", () => renderSpeed(ui.overrideSpeed, ui.overrideSpeedValue));

  ui.overridePreview.addEventListener("click", () => {
    const narration = narrationFor(activeFeed());
    sample.play(ui.overridePreview, {
      engine: narration.engine,
      model: narration.model,
      voice: ui.overrideVoice.value,
      speed: Number(ui.overrideSpeed.value),
    });
  });

  ui.overrideReset.addEventListener("click", () => {
    override = null;
    ui.voiceDialog.close();
    renderComposer();
  });

  ui.voiceDialog.addEventListener("close", () => {
    sample.stop();
    if (ui.voiceDialog.returnValue !== "apply") return;
    const base = activeFeed().narration;
    const voice = ui.overrideVoice.value;
    const speed = Number(ui.overrideSpeed.value);
    override = voice === base.voice && speed === base.speed ? null : { voice, speed };
    renderComposer();
  });

  /* Episodes */

  function renderEpisodes(episodes) {
    const nodes = new Map(Array.from(ui.episodeList.children).map((node) => [node.dataset.episodeId, node]));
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
    player.markEpisodes();
  }

  function wireEpisode(node, id) {
    node.querySelector(".btn-delete").addEventListener("click", () => removeEpisode(id));
    node.querySelector(".btn-retry").addEventListener("click", () => retryEpisode(id));
    node.querySelector(".btn-play").addEventListener("click", () => {
      const episode = state.episodes.find((item) => item.id === id);
      if (episode) player.toggleEpisode(episode);
    });
    node.querySelector(".episode__image").addEventListener("error", (event) => {
      node.dataset.imageFailed = event.currentTarget.src;
      node.classList.remove("has-image");
    });
  }

  function statusText(episode) {
    const progress = episode.progress;
    if (episode.status === "working" && episode.kind === "article") {
      return progress && progress.total > 0 ? `Narrating ${progress.done} / ${progress.total}` : "Reading article";
    }
    if (episode.status === "working") return "Downloading";
    return statusLabels[episode.status] || episode.status;
  }

  function updateEpisode(node, episode) {
    const title = episodeTitle(episode);
    node.dataset.status = episode.status;
    node.dataset.kind = episode.kind || "video";
    node.querySelector(".status-text").textContent = statusText(episode);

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
    ];
    if (episode.kind === "article" && episode.narration && episode.status !== "ready") {
      meta.splice(1, 0, `${describeVoice(episode.narration.voice).name} · ${formatRate(episode.narration.speed)}`);
    }
    node.querySelector(".episode__meta").textContent = meta.filter(Boolean).join(" · ");

    const bar = node.querySelector(".episode__progress");
    const progress = episode.progress;
    bar.hidden = !(episode.status === "working" && progress && progress.total > 0);
    if (!bar.hidden) bar.style.setProperty("--progress", String(progress.done / progress.total));

    const error = node.querySelector(".episode__error");
    if (episode.status === "failed" && episode.error) {
      error.textContent = episode.error;
      error.hidden = false;
    } else {
      error.textContent = "";
      error.hidden = true;
    }

    node.querySelector(".btn-play").hidden = !(episode.status === "ready" && episode.mediaUrl);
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
    node.querySelector(".btn-play").setAttribute("aria-label", `Play ${title}`);
  }

  function episodeTitle(episode) {
    if (episode.title) return episode.title;
    if (episode.status === "queued" || episode.status === "working") {
      return episode.kind === "article" ? "Fetching article…" : "Fetching video details…";
    }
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

  function formatClock(totalSeconds) {
    const total = Math.max(0, Math.floor(totalSeconds || 0));
    const hours = Math.floor(total / 3600);
    const minutes = Math.floor((total % 3600) / 60);
    const seconds = String(total % 60).padStart(2, "0");
    return hours > 0 ? `${hours}:${String(minutes).padStart(2, "0")}:${seconds}` : `${minutes}:${seconds}`;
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
    return date.getFullYear() === new Date().getFullYear() ? dateThisYear.format(date) : dateWithYear.format(date);
  }

  function adjustFeedCount(feedID, delta) {
    const feed = state.feeds.find((item) => item.id === feedID);
    if (feed) feed.episodeCount = Math.max(0, (feed.episodeCount || 0) + delta);
  }

  function schedulePoll(delay) {
    window.clearTimeout(pollTimer);
    const active = state.episodes.some((episode) => episode.status === "queued" || episode.status === "working");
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
      ui.dialog.addEventListener("close", () => resolve(ui.dialog.returnValue === "confirm"), { once: true });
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
      player.forget(id);
      render();
      schedulePoll(1000);
      toast("Episode removed.");
    } catch (error) {
      toast(error.message || "Couldn't remove that episode.", "error");
    }
  }

  async function retryEpisode(id) {
    try {
      const episode = await request(`/api/episodes/${encodeURIComponent(id)}/retry`, { method: "POST" });
      state.episodes = state.episodes.map((item) => (item.id === episode.id ? episode : item));
      render();
      schedulePoll(1000);
      toast("Retrying episode.");
    } catch (error) {
      toast(error.message || "Couldn't retry that episode.", "error");
    }
  }

  /* Player */

  const player = {
    episode: null,
    chapters: [],
    cues: [],
    restored: false,
    lastSave: 0,
    dragging: false,

    open(episode, { autoplay = true } = {}) {
      this.episode = episode;
      this.chapters = [];
      this.cues = [];
      ui.audio.src = episode.mediaUrl;
      ui.audio.playbackRate = Number(readStorage("podmaker.playbackRate")) || 1;
      ui.playerTitle.textContent = episodeTitle(episode);
      const feed = state.feeds.find((item) => item.id === episode.feedId);
      const art = episode.imageUrl || (feed && feed.imageUrl) || "";
      if (art) {
        ui.playerArt.src = art;
      } else {
        ui.playerArt.removeAttribute("src");
      }
      this.renderSubtitle();
      this.renderRate();
      ui.player.hidden = false;
      document.body.classList.add("has-player");
      ui.playerChapters.hidden = true;
      ui.playerChapterList.hidden = true;
      ui.playerChapters.setAttribute("aria-expanded", "false");
      writeStorage("podmaker.lastEpisode", episode.id);
      this.loadExtras(episode);
      this.setMediaSession(episode, art);
      if (autoplay) ui.audio.play().catch(() => {});
      this.markEpisodes();
    },

    toggleEpisode(episode) {
      if (this.episode && this.episode.id === episode.id) {
        this.toggle();
        return;
      }
      sample.stop();
      this.open(episode);
    },

    toggle() {
      if (!this.episode) return;
      if (ui.audio.paused) {
        sample.stop();
        ui.audio.play().catch(() => {});
      } else {
        ui.audio.pause();
      }
    },

    pause() {
      if (!ui.audio.paused) ui.audio.pause();
    },

    seekBy(seconds) {
      if (!this.episode) return;
      ui.audio.currentTime = Math.max(0, Math.min(ui.audio.duration || 0, ui.audio.currentTime + seconds));
    },

    close() {
      this.savePosition();
      ui.audio.pause();
      ui.audio.removeAttribute("src");
      ui.audio.load();
      this.episode = null;
      ui.player.hidden = true;
      document.body.classList.remove("has-player");
      writeStorage("podmaker.lastEpisode", "");
      if ("mediaSession" in navigator) navigator.mediaSession.metadata = null;
      this.markEpisodes();
    },

    forget(id) {
      writeStorage(`podmaker.position.${id}`, "");
      if (this.episode && this.episode.id === id) this.close();
    },

    // Reopen whatever was playing last, paused, so a reload resumes the queue.
    restore() {
      if (this.restored) return;
      this.restored = true;
      const id = readStorage("podmaker.lastEpisode");
      const episode = state.episodes.find((item) => item.id === id && item.status === "ready" && item.mediaUrl);
      if (episode) this.open(episode, { autoplay: false });
    },

    async loadExtras(episode) {
      const [chapters, cues] = await Promise.all([
        episode.chaptersUrl ? fetchJSON(episode.chaptersUrl).then((doc) => doc.chapters || []) : [],
        episode.transcriptUrl ? fetchText(episode.transcriptUrl).then(parseVTT) : [],
      ]);
      if (this.episode !== episode) return;
      this.chapters = chapters.filter((chapter) => typeof chapter.startTime === "number" && chapter.title);
      this.cues = cues;
      ui.playerChapters.hidden = this.chapters.length < 2;
      ui.playerChapterList.replaceChildren(
        ...this.chapters.map((chapter) => {
          const item = document.createElement("li");
          const button = document.createElement("button");
          button.type = "button";
          const title = document.createElement("span");
          title.textContent = chapter.title;
          const time = document.createElement("time");
          time.textContent = formatClock(chapter.startTime);
          button.append(title, time);
          button.addEventListener("click", () => {
            ui.audio.currentTime = chapter.startTime;
            if (ui.audio.paused) ui.audio.play().catch(() => {});
          });
          item.append(button);
          return item;
        })
      );
      this.renderSubtitle();
    },

    currentChapterIndex() {
      const now = ui.audio.currentTime;
      let index = -1;
      this.chapters.forEach((chapter, i) => {
        if (chapter.startTime <= now + 0.25) index = i;
      });
      return index;
    },

    renderSubtitle() {
      if (!this.episode) return;
      const now = ui.audio.currentTime;
      const cue = !ui.audio.paused && this.cues.find((item) => item.start <= now && now < item.end);
      const chapter = this.chapters[this.currentChapterIndex()];
      ui.playerSubtitle.classList.toggle("is-caption", Boolean(cue));
      ui.playerSubtitle.textContent = cue
        ? cue.text
        : [chapter && chapter.title !== this.episode.title && chapter.title, this.episode.author]
            .filter(Boolean)
            .join(" · ") || "PodMaker";
      const current = this.currentChapterIndex();
      Array.from(ui.playerChapterList.children).forEach((item, i) => item.classList.toggle("is-current", i === current));
    },

    renderTime() {
      const duration = Number.isFinite(ui.audio.duration) ? ui.audio.duration : this.episode.durationSeconds || 0;
      ui.playerSeek.max = String(Math.floor(duration));
      if (!this.dragging) ui.playerSeek.value = String(Math.floor(ui.audio.currentTime));
      const at = this.dragging ? Number(ui.playerSeek.value) : ui.audio.currentTime;
      ui.playerElapsed.textContent = formatClock(at);
      ui.playerRemaining.textContent = `-${formatClock(duration - at)}`;
    },

    renderRate() {
      ui.playerSpeed.textContent = formatRate(ui.audio.playbackRate);
      ui.playerSpeed.setAttribute("aria-label", `Playback speed ${formatRate(ui.audio.playbackRate)}`);
    },

    cycleRate() {
      const index = playbackRates.indexOf(ui.audio.playbackRate);
      const next = playbackRates[(index + 1) % playbackRates.length];
      ui.audio.playbackRate = next;
      writeStorage("podmaker.playbackRate", String(next));
      this.renderRate();
    },

    savePosition(force = true) {
      if (!this.episode) return;
      const now = Date.now();
      if (!force && now - this.lastSave < 5000) return;
      this.lastSave = now;
      const at = ui.audio.currentTime;
      const nearEnd = ui.audio.duration && at > ui.audio.duration - 15;
      writeStorage(`podmaker.position.${this.episode.id}`, at > 5 && !nearEnd ? String(Math.floor(at)) : "");
    },

    resumePosition() {
      if (!this.episode) return;
      const saved = Number(readStorage(`podmaker.position.${this.episode.id}`));
      if (saved > 0 && saved < (ui.audio.duration || Infinity) - 15) ui.audio.currentTime = saved;
    },

    markEpisodes() {
      const id = this.episode ? this.episode.id : "";
      const playing = Boolean(id) && !ui.audio.paused;
      for (const node of ui.episodeList.children) {
        const current = node.dataset.episodeId === id;
        node.classList.toggle("is-current", current);
        node.classList.toggle("is-playing", current && playing);
        const label = node.querySelector(".btn-play__label");
        if (label) label.textContent = current && playing ? "Pause" : current ? "Resume" : "Play";
      }
      ui.player.classList.toggle("is-playing", playing);
      ui.playerToggle.setAttribute("aria-label", playing ? "Pause" : "Play");
    },

    setMediaSession(episode, art) {
      if (!("mediaSession" in navigator)) return;
      const feed = state.feeds.find((item) => item.id === episode.feedId);
      navigator.mediaSession.metadata = new MediaMetadata({
        title: episodeTitle(episode),
        artist: episode.author || "",
        album: feed ? feed.title : "PodMaker",
        artwork: art ? [{ src: new URL(art, window.location.origin).href }] : [],
      });
    },

    updatePositionState() {
      if (!("mediaSession" in navigator) || !navigator.mediaSession.setPositionState) return;
      if (!Number.isFinite(ui.audio.duration)) return;
      try {
        navigator.mediaSession.setPositionState({
          duration: ui.audio.duration,
          playbackRate: ui.audio.playbackRate,
          position: Math.min(ui.audio.currentTime, ui.audio.duration),
        });
      } catch {}
    },
  };

  async function fetchJSON(url) {
    try {
      const response = await fetch(url, { credentials: "same-origin" });
      return response.ok ? await response.json() : {};
    } catch {
      return {};
    }
  }

  async function fetchText(url) {
    try {
      const response = await fetch(url, { credentials: "same-origin" });
      return response.ok ? await response.text() : "";
    } catch {
      return "";
    }
  }

  function parseVTT(text) {
    const toSeconds = (stamp) => {
      const parts = stamp.trim().split(" ")[0].split(":").map(Number);
      return parts.reduce((total, part) => total * 60 + part, 0);
    };
    const cues = [];
    for (const block of text.replace(/\r/g, "").split(/\n{2,}/)) {
      const lines = block.split("\n");
      const timing = lines.findIndex((line) => line.includes("-->"));
      if (timing < 0) continue;
      const [start, end] = lines[timing].split("-->").map(toSeconds);
      const words = lines.slice(timing + 1).join(" ").trim();
      if (words && Number.isFinite(start) && Number.isFinite(end)) cues.push({ start, end, text: words });
    }
    return cues;
  }

  ui.playerToggle.addEventListener("click", () => player.toggle());
  ui.playerBack.addEventListener("click", () => player.seekBy(-15));
  ui.playerForward.addEventListener("click", () => player.seekBy(30));
  ui.playerSpeed.addEventListener("click", () => player.cycleRate());
  ui.playerClose.addEventListener("click", () => player.close());
  ui.playerChapters.addEventListener("click", () => {
    const open = ui.playerChapterList.hidden;
    ui.playerChapterList.hidden = !open;
    ui.playerChapters.setAttribute("aria-expanded", String(open));
  });
  ui.playerSeek.addEventListener("input", () => {
    player.dragging = true;
    player.renderTime();
  });
  ui.playerSeek.addEventListener("change", () => {
    player.dragging = false;
    ui.audio.currentTime = Number(ui.playerSeek.value);
  });

  ui.audio.addEventListener("loadedmetadata", () => {
    player.resumePosition();
    player.renderTime();
  });
  ui.audio.addEventListener("timeupdate", () => {
    if (!player.episode) return;
    player.renderTime();
    player.renderSubtitle();
    player.savePosition(false);
    player.updatePositionState();
  });
  for (const type of ["play", "pause"]) {
    ui.audio.addEventListener(type, () => {
      player.markEpisodes();
      player.renderSubtitle();
      player.savePosition();
    });
  }
  ui.audio.addEventListener("ended", () => {
    if (player.episode) writeStorage(`podmaker.position.${player.episode.id}`, "");
    player.markEpisodes();
  });
  ui.audio.addEventListener("ratechange", () => player.updatePositionState());
  window.addEventListener("pagehide", () => player.savePosition());

  if ("mediaSession" in navigator) {
    const handlers = {
      play: () => player.toggle(),
      pause: () => player.pause(),
      seekbackward: (details) => player.seekBy(-(details.seekOffset || 15)),
      seekforward: (details) => player.seekBy(details.seekOffset || 30),
      seekto: (details) => {
        ui.audio.currentTime = details.seekTime;
      },
    };
    for (const [action, handler] of Object.entries(handlers)) {
      try {
        navigator.mediaSession.setActionHandler(action, handler);
      } catch {}
    }
  }

  document.addEventListener("keydown", (event) => {
    if (!player.episode || event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey) return;
    const target = event.target;
    const typing = target.closest("input, textarea, select, [contenteditable]") && target.type !== "range";
    if (typing || document.querySelector("dialog[open]")) return;
    if (event.key === " " && !target.closest("button, a")) {
      event.preventDefault();
      player.toggle();
    } else if (event.key === "ArrowLeft" && target.type !== "range") {
      event.preventDefault();
      player.seekBy(-15);
    } else if (event.key === "ArrowRight" && target.type !== "range") {
      event.preventDefault();
      player.seekBy(30);
    }
  });

  /* Feed dialog */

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
        ? "Give your new feed a name, a little context, and a voice."
        : "Update how this feed looks in your podcast app and how its articles sound.";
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
        ui.artworkHint.textContent = "No custom artwork yet. The default cover is used.";
      }
    }

    // A new feed starts from the active feed's voice, which is usually the
    // one you already like.
    const fallback = { engine: "", model: "", voice: "", speed: 1, intro: "", outro: "" };
    setupNarration((feed && feed.narration) || fallback);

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
    ui.saveFeedLabel.textContent = value ? "Saving…" : feedDialogMode === "create" ? "Create feed" : "Save changes";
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
    sample.stop();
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
    if (state.engines.length > 0) {
      data.append("narrationEngine", ui.engine.value);
      if (ui.model.value) data.append("narrationModel", ui.model.value);
      if (ui.voice.value) data.append("narrationVoice", ui.voice.value);
      data.append("narrationSpeed", ui.speed.value);
      data.append("narrationIntro", ui.intro.value);
      data.append("narrationOutro", ui.outro.value);
    }

    setSavingFeed(true);
    ui.feedFormError.hidden = true;
    try {
      const path = feedDialogMode === "create" ? "/api/feeds" : `/api/feeds/${encodeURIComponent(editingFeedID)}`;
      const feed = await request(path, { method: feedDialogMode === "create" ? "POST" : "PUT", body: data });

      if (feedDialogMode === "create") {
        state.feeds.push(feed);
        activeFeedID = feed.id;
        writeStorage("podmaker.activeFeed", feed.id);
        toast(`Feed “${feed.title}” created.`);
      } else {
        state.feeds = state.feeds.map((item) => (item.id === feed.id ? feed : item));
        toast("Feed details saved.");
      }
      override = null;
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
