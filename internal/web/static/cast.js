"use strict";
(() => {
  if (window.filesCast) return;
  const panel = document.querySelector("#cast-controller");
  if (!panel) return;
  const status = panel.querySelector("[data-cast-status]");
  let context, player, remote, sdkRequested = false;
  const controls = panel.querySelector("[data-cast-controls]");
  const photos = panel.querySelector("[data-cast-photos]");
  const videos = panel.querySelector("[data-cast-video]");
  const api = {
    async create(source) {
      const response = await fetch(source.endpoint, { method: "POST", credentials: "same-origin", redirect: "error",
        headers: { "Content-Type": "application/x-www-form-urlencoded", Accept: "application/json" },
        body: new URLSearchParams({ path: source.path, mode: source.mode }) });
      if (!response.ok) throw { safeMessage: response.status === 422 ? "This folder has no pictures, or the selected path is invalid." : "Unable to prepare playback. Check access, file format, and storage availability." };
      return response.json();
    },
    async remove(endpoint) {
      const response = await fetch(endpoint, { method: "POST", credentials: "same-origin", redirect: "error", headers: { Accept: "application/json", "Content-Type": "application/x-www-form-urlencoded" }, body: "" });
      if (!response.ok && response.status !== 404) throw new Error("cleanup failed");
    }
  };
  const owns = op => {
    const session = context?.getCurrentSession();
    return session && session === op.session && op.sent?.has(session.getMediaSession()?.media?.contentId);
  };
  const adapter = {
    pick() {
      if (!context) throw new Error("SDK unavailable");
      if (context.getSessionState() === cast.framework.SessionState.SESSION_ENDING) {
        throw { safeMessage: "Cast is disconnecting. Wait a moment, then choose a device again." };
      }
      const session = context.getCurrentSession();
      if (session) return Promise.resolve(session);
      return context.requestSession().then(() => {
        const selected = context.getCurrentSession();
        if (!selected) throw { safeMessage: "Unable to connect to the Cast device. Try again." };
        return selected;
      }, error => {
        if (error === chrome.cast.ErrorCode.CANCEL || error?.code === chrome.cast.ErrorCode.CANCEL) throw { cancelled: true };
        throw { safeMessage: "Unable to connect to the Cast device. Check its availability and try again." };
      });
    },
    async load(op, entry) {
      // Keep preparation errors separate from the receiver's LOAD failure.
      let response;
      try {
        response = await fetch(entry.url, { method: "HEAD", credentials: "omit", redirect: "error", cache: "no-store" });
      } catch {
        throw { preparationStatus: 0 };
      }
      if (!response.ok) throw { preparationStatus: response.status, authorization: [401, 403, 404, 410].includes(response.status) };
      if (controller.operation !== op || op.disconnected || context.getCurrentSession() !== op.session) throw new Error("stale session");
      const info = new chrome.cast.media.MediaInfo(entry.url, entry.mime);
      info.streamType = op.data.mode === "slideshow" ? chrome.cast.media.StreamType.OTHER : chrome.cast.media.StreamType.BUFFERED;
      info.metadata = op.data.mode === "slideshow" ? new chrome.cast.media.PhotoMediaMetadata() : new chrome.cast.media.MovieMediaMetadata();
      info.metadata.title = entry.name;
      const request = new chrome.cast.media.LoadRequest(info);
      request.autoplay = true;
      op.sent ||= new Set();
      op.sent.add(entry.url);
      await op.session.loadMedia(request);
    },
    stop(op) {
      const session = context?.getCurrentSession();
      if (!session || session !== op.session || context.getSessionState() === cast.framework.SessionState.SESSION_ENDING) return;
      const contentId = session.getMediaSession()?.media?.contentId;
      // Empty/idle sessions still need releasing. Never terminate media that
      // has been replaced by an operation this controller does not own.
      if (contentId && !op.sent?.has(contentId)) return;
      context.endCurrentSession(true);
      availability();
    },
    toggle(op) { if (owns(op)) remote.playOrPause(); },
    reconnect(op) {
      const session = context?.getCurrentSession();
      if (!session || session.getSessionId() !== op.session.getSessionId()) return false;
      op.session = session;
      return true;
    }
  };
  const controller = new FilesCastController(adapter, api, { now: () => Date.now(), setTimeout: (fn, delay) => window.setTimeout(fn, delay), clearTimeout: id => window.clearTimeout(id) }, state => {
    panel.hidden = !state.message && !state.operation;
    status.textContent = state.message || "";
    const op = state.operation;
    controls.hidden = !op;
    panel.querySelector("[data-cast-toggle]").hidden = !op?.data;
    photos.hidden = op?.data?.mode !== "slideshow";
    videos.hidden = op?.data?.mode !== "video";
    panel.querySelector("[data-cast-toggle]").textContent = op?.data?.mode === "slideshow" ? (op.playing ? filesText("Pause") : filesText("Resume")) : (player?.isPaused ? filesText("Play") : filesText("Pause"));
    panel.querySelector("[data-cast-expiry]").textContent = op?.data ? filesText("Access expires {date}.", {date: new Date(op.data.expires).toLocaleString(document.documentElement.lang || undefined)}) : "";
    panel.querySelector("[data-cast-interval]").value = op?.interval / 1000 || 10;
    panel.querySelector("[data-cast-shuffle]").checked = !!op?.shuffled;
    panel.querySelector("[data-cast-loop]").checked = !!op?.loop;
  }, filesText);
  window.filesCast = controller;
  function remoteState() {
    const op = controller.operation;
    if (op?.loaded && player.isConnected === false && !op.disconnected) { controller.disconnect(); return; }
    if (!op?.data || op.data.mode !== "video" || !owns(op)) return;
    panel.querySelector("[data-cast-toggle]").textContent = player.isPaused ? filesText("Play") : filesText("Pause");
    const seek = panel.querySelector("[data-cast-seek]");
    seek.disabled = !player.canSeek || !player.duration;
    seek.value = player.duration ? 100 * player.currentTime / player.duration : 0;
    panel.querySelector("[data-cast-time]").textContent = filesText("{position} / {total} seconds", {position: Math.floor(player.currentTime || 0), total: Math.floor(player.duration || 0)});
    panel.querySelector("[data-cast-volume]").value = player.volumeLevel;
    if (op.loaded && !controller.flight && player.playerState === chrome.cast.media.PlayerState.IDLE && player.isMediaLoaded === false) {
      controller.stop("Video ended or was stopped on the receiver.");
    }
  }
  function availability() {
    const ending = !!context && context.getSessionState() === cast.framework.SessionState.SESSION_ENDING;
    const available = !!context && !ending && context.getCastState() !== cast.framework.CastState.NO_DEVICES_AVAILABLE;
    document.querySelectorAll("[data-cast]").forEach(button => {
      button.disabled = !available;
      button.title = ending ? filesText("Disconnecting the Cast session…") : (available ? filesText("Cast to the connected receiver or choose a device") : filesText("Requires HTTPS, supported Chrome, and a reachable Cast device"));
    });
  }
  window.__onGCastApiAvailable = available => {
    if (!available) return;
    context = cast.framework.CastContext.getInstance();
    context.setOptions({ receiverApplicationId: chrome.cast.media.DEFAULT_MEDIA_RECEIVER_APP_ID,
      autoJoinPolicy: chrome.cast.AutoJoinPolicy.ORIGIN_SCOPED, resumeSavedSession: false });
    player = new cast.framework.RemotePlayer();
    remote = new cast.framework.RemotePlayerController(player);
    remote.addEventListener(cast.framework.RemotePlayerEventType.ANY_CHANGE, remoteState);
    context.addEventListener(cast.framework.CastContextEventType.CAST_STATE_CHANGED, availability);
    context.addEventListener(cast.framework.CastContextEventType.SESSION_STATE_CHANGED, event => {
      if ([cast.framework.SessionState.SESSION_ENDED, cast.framework.SessionState.SESSION_ENDING].includes(event.sessionState)) controller.disconnect();
      availability();
    });
    availability();
  };
  function init() {
    availability();
    if (!document.querySelector("[data-cast]") || sdkRequested || !window.isSecureContext) return;
    sdkRequested = true;
    const script = document.createElement("script");
    script.src = "https://www.gstatic.com/cv/js/sender/v1/cast_sender.js?loadCastFramework=1";
    script.referrerPolicy = "no-referrer";
    script.onerror = () => { if (!controller.operation) controller.report("Cast SDK could not load. Check browser support and network access."); };
    document.head.append(script);
  }
  document.addEventListener("htmx:afterSwap", init);
  document.addEventListener("visibilitychange", () => controller.visibility(document.hidden));
  document.addEventListener("click", event => {
    const button = event.target.closest("[data-cast]");
    if (button) { event.preventDefault(); controller.start({ endpoint: button.dataset.cast, path: button.dataset.path, mode: button.dataset.mode }); }
    if (event.target.closest("[data-cast-stop]")) controller.stop();
    if (event.target.closest("[data-cast-toggle]")) controller.toggle();
    if (event.target.closest("[data-cast-next]")) controller.move(1);
    if (event.target.closest("[data-cast-previous]")) controller.move(-1);
    if (event.target.closest("[data-cast-retry]")) controller.retry();
  });
  document.addEventListener("change", event => {
    const op = controller.operation;
    if (event.target.matches("[data-cast-interval]")) controller.interval(event.target.value);
    if (event.target.matches("[data-cast-shuffle]")) controller.shuffle(event.target.checked);
    if (event.target.matches("[data-cast-loop]") && op) op.loop = event.target.checked;
    if (event.target.matches("[data-cast-seek]") && op && owns(op)) { player.currentTime = Number(event.target.value) * player.duration / 100; remote.seek(); }
    if (event.target.matches("[data-cast-volume]") && op && owns(op)) { player.volumeLevel = Number(event.target.value); remote.setVolumeLevel(); }
  });
  init();
})();
