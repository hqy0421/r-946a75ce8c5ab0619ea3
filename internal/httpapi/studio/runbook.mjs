import { api } from "./api.mjs";
import { crewNotes } from "./crew.mjs";
import { button, choices, detail, edition, element, node, range, scoreStrip, seconds, singerName, status, table } from "./elements.mjs";

const actions = { enter: "Enter", hold: "Hold position", exit: "Exit", switch: "Change voice", off: "Off" };
const reasons = {
  no_eligible_singer: "No eligible singer",
  all_eligible_singers_assigned: "Eligible singers already placed",
  adjacent_transition_conflict: "Not enough time for a voice change",
  unfilled: "Open in this assignment",
};

function callRows(song) {
  if (!song.calls.length) return node("p", "No stage movement in this song.", { class: "note" });
  return table(["Singer", "Action", "Voice", "Chair", "Time needed"],
    song.calls.map(call => [call.name, actions[call.action] ?? call.action, call.voice || "—", call.chair_id || "—",
      call.action === "switch" ? seconds(call.required_seconds ?? 0) : "—"]));
}

function stageSong(runbook, song, showChair) {
  const card = node("article", null, { class: "panel stage-song" });
  const title = node("div", null, { class: "section-title" });
  const when = song.starts_at ? song.starts_at + " – " + song.ends_at : seconds(song.gap_before_seconds) + " before";
  const badges = node("span", null, { class: "title-badges" });
  badges.append(node("span", when, { class: "badge" }));
  if (song.performed) {
    badges.append(node("span", "Sung · actual cast", { class: "badge performed-badge" }));
  } else if (runbook.horizon?.through_song_id) {
    badges.append(node("span", "New arrangement · new calls", { class: "badge new-badge" }));
  }
  title.append(node("h3", song.number + ". " + song.title), badges);
  card.append(title);
  if (song.accompanist || song.cue) {
    const cue = node("div", null, { class: "cue" });
    if (song.accompanist) cue.append(node("p", "Accompanist · " + song.accompanist));
    if (song.cue) cue.append(node("p", song.cue));
    card.append(cue);
  }
  const seats = song.seats.map(seat => [
    seat.chair_id, seat.voice, range(seat.range), seat.name || "Open chair",
    reasons[seat.gap_reason] ?? "—",
    button("Check", () => showChair(song.id, seat.chair_id, runbook.plan_id, runbook.revision), "unprinted"),
  ]);
  const callsDetail = detail("Stage calls", callRows(song));
  // The un-sung segment's fresh call positions are the whole point of the
  // live edition: keep that call sheet open on the stage book.
  if (runbook.horizon?.through_song_id && !song.performed) callsDetail.open = true;
  card.append(table(["Chair", "Voice", "MIDI", "Singer", "Coverage", "Eligibility"], seats), callsDetail);
  return card;
}

function renderComparison(data, program) {
  const panel = node("div");
  const { comparison } = data;
  const touched = comparison.songs.filter(item => item.changes.length);
  if (!touched.length) {
    panel.append(node("p", "These editions assign the same singers to each chair.", { class: "note" }));
    return panel;
  }
  panel.append(node("p", edition(data.against) + " → " + edition(data.revision)));
  for (const song of touched) {
    panel.append(node("h4", song.title), node("p", song.newly_empty + " newly empty · " +
      song.newly_covered + " newly covered · " + song.recast + " reassigned", { class: "note" }));
    panel.append(table(["Chair", "Voice", "Before", "After"], song.changes.map(item =>
      [item.chair_id, item.voice, singerName(program, item.from), singerName(program, item.to)])));
  }
  return panel;
}

export function setupStage(program, showChair, refreshCatalog) {
  const selector = element("plan-select");
  const editions = element("revision-select");
  const against = element("against");
  const songs = element("song-focus");
  const notice = element("stage-status");
  const output = element("stage-result");
  const compare = element("comparison");
  const castCSV = element("casting-export");
  const cueCSV = element("cue-export");
  const print = element("print-cues");
  const form = element("withdraw");
  const singer = form.elements.singer;
  const withdrawButton = form.querySelector("button");
  const livePanel = element("live-panel");
  const progressSong = element("progress-song");
  const markProgressButton = element("mark-progress");
  const progressStatus = element("progress-status");
  const liveForm = element("live-change");
  const liveKind = element("live-kind");
  const liveSinger = element("live-singer");
  const liveStart = element("live-start");
  const liveSubmit = element("live-submit");
  const liveStatus = element("live-status");
  const checkpointTag = element("live-checkpoint-tag");
  let catalog = [];
  let current = null;
  let liveEntry = null;
  let liveLatest = 0;
  let liveBusy = false;
  let opening = 0;
  let checking = 0;
  let busy = false;
  const notes = crewNotes();

  function songTitle(id) {
    return program.songs.find(song => song.id === id)?.title ?? id;
  }

  function latestExcluded(entry) {
    return new Set(entry.withdrawals.at(-1)?.excluded ?? []);
  }

  function renderCheckpointTag() {
    const lastID = liveEntry?.progress?.last_song_id ?? "";
    if (lastID) {
      checkpointTag.textContent = "Checkpoint: " + songTitle(lastID);
      checkpointTag.classList.add("is-set");
    } else {
      checkpointTag.textContent = "No checkpoint yet";
      checkpointTag.classList.remove("is-set");
    }
  }

  function populateLiveSingers() {
    const excluded = latestExcluded(liveEntry ?? { withdrawals: [] });
    const mode = liveKind.value;
    const roster = program.singers.filter(member =>
      mode === "return" ? excluded.has(member.id) : !excluded.has(member.id));
    choices(liveSinger, roster.map(member => [member.id, member.name]));
    return roster.length;
  }

  function populateLiveStart() {
    const lastID = liveEntry?.progress?.last_song_id ?? "";
    const through = program.songs.findIndex(song => song.id === lastID);
    if (!liveEntry?.progress || through < 0) {
      choices(liveStart, [["", "Mark the last sung song first"]]);
      liveStart.disabled = true;
      return false;
    }
    const firstUnsung = program.songs[through + 1];
    if (!firstUnsung) {
      choices(liveStart, [["", "Program complete — no un-sung song"]]);
      liveStart.disabled = true;
      return false;
    }
    choices(liveStart, [[firstUnsung.id, (through + 2) + ". " + firstUnsung.title + " — first un-sung"]]);
    liveStart.disabled = false;
    return true;
  }

  function syncLiveControls(viewedRevision) {
    const onLatest = viewedRevision === liveLatest;
    const hasCheckpoint = Boolean(liveEntry?.progress?.last_song_id);
    const singerCount = liveSinger.options.length;
    markProgressButton.disabled = liveBusy || !current;
    liveSubmit.disabled = liveBusy || !current || !onLatest || !hasCheckpoint ||
      liveStart.disabled || singerCount === 0 || !liveSinger.value;
    if (!onLatest && current) {
      status(liveStatus, "The live desk publishes on the latest edition (" + edition(liveLatest) +
        "). Switch the Edition selector back to it to send a withdrawal or return.");
    }
  }

  function populateLivePanel(entry, viewedRevision) {
    liveEntry = entry;
    liveLatest = entry.withdrawals.length;
    choices(progressSong,
      [["", "Choose the last song actually sung…"],
        ...program.songs.map((song, index) => [song.id, (index + 1) + ". " + song.title])],
      entry.progress?.last_song_id ?? "");
    renderCheckpointTag();
    populateLiveStart();
    populateLiveSingers();
    syncLiveControls(viewedRevision);
  }

  async function markCheckpoint() {
    if (liveBusy || !current) return;
    const songID = progressSong.value;
    if (!songID) {
      status(progressStatus, "Choose the last song that was actually sung.", true);
      return;
    }
    liveBusy = true;
    syncLiveControls(current.revision);
    status(progressStatus, "Freezing the lineups actually performed…");
    try {
      const updated = await api.markProgress(current.plan_id, songID);
      await refreshCatalog();
      await open(current.plan_id, updated.withdrawals.length);
      status(progressStatus, "Checkpoint after “" + songTitle(songID) +
        "” saved; its performed cast is frozen and will not be re-planned.");
    } catch (error) {
      status(progressStatus, error.message, true);
      if (error.status === 409 && selector.value === current.plan_id) {
        await refreshCatalog();
        await open(current.plan_id);
      }
    } finally {
      liveBusy = false;
      syncLiveControls(current?.revision ?? liveLatest);
    }
  }

  async function submitLiveChange(event) {
    event.preventDefault();
    if (liveBusy || !current || liveSubmit.disabled) return;
    const id = current.plan_id;
    const kind = liveKind.value;
    const singerID = liveSinger.value;
    const startID = liveStart.value;
    if (!singerID || !startID) return;
    const person = singerName(program, singerID);
    const message = "Publish " + person + "'s " +
      (kind === "return" ? "return (归队)" : "withdrawal (退演)") +
      " starting at “" + songTitle(startID) + "”? The performed prefix stays exactly as sung.";
    if (!window.confirm(message)) return;
    liveBusy = true;
    syncLiveControls(current.revision);
    status(liveStatus, "Re-arranging the un-sung segment from the frozen actual lineup…");
    try {
      const updated = kind === "return"
        ? await api.liveReturn(id, singerID, startID)
        : await api.liveWithdraw(id, singerID, startID);
      await refreshCatalog();
      await open(id, updated.withdrawals.length);
      const outcome = kind === "return" ? " has returned to" : " has withdrawn from";
      status(liveStatus, person + outcome + " “" + songTitle(startID) + "”. " +
        edition(updated.withdrawals.length) +
        " is published: the stage book shows the new calls for the un-sung segment and the original cast of the performed songs.");
    } catch (error) {
      status(liveStatus, error.message, true);
      if (error.status === 409 && selector.value === id) {
        await refreshCatalog();
        await open(id);
      }
    } finally {
      liveBusy = false;
      syncLiveControls(current?.revision ?? liveLatest);
    }
  }

  markProgressButton.addEventListener("click", markCheckpoint);
  liveKind.addEventListener("change", () => {
    populateLiveSingers();
    syncLiveControls(current?.revision ?? liveLatest);
  });
  liveForm.addEventListener("submit", submitLiveChange);

  function disableOutputs() {
    castCSV.hidden = cueCSV.hidden = true;
    print.disabled = true;
    element("stage-tools").hidden = true;
    livePanel.hidden = true;
    current = null;
    liveEntry = null;
    output.replaceChildren();
    notes.close();
  }

  function setCatalog(entries) {
    catalog = entries;
    const keep = selector.value;
    choices(selector, [["", "Choose a plan"], ...entries.map(entry => [entry.id, entry.id])], keep);
    selector.disabled = !entries.length;
    if (!entries.length) status(notice, "Publish a lineup to open its stage book.");
  }

  function horizonBanner(run) {
    const horizon = run.horizon;
    if (!horizon?.through_song_id) return null;
    const banner = node("div", null, { class: "horizon-banner", id: "horizon-banner" });
    banner.append(node("strong", "Live boundary · checkpoint"));
    const performed = horizon.through_title || horizon.through_song_id;
    const start = horizon.start_title || horizon.start_song_id || "the next song";
    banner.append(node("p", "Songs through “" + performed +
      "” are the exact lineups actually sung and stay unchanged. The un-sung segment from “" + start +
      "” shows the new positions and calls, anchored to that frozen last actual lineup."));
    return banner;
  }

  function display() {
    if (!current) return;
    const activeSong = songs.value;
    const songsToDraw = current.songs.filter(song => !activeSong || song.id === activeSong);
    const cover = node("header", null, { class: "run-cover" });
    const plan = current.plan_id + " · " + edition(current.revision);
    cover.append(node("h3", current.program), node("p", plan));
    const facts = [current.venue, current.day, current.stage_lead ? "Stage lead " + current.stage_lead : null,
      current.ends_at ? "Expected end " + current.ends_at : null].filter(Boolean);
    if (facts.length) cover.append(node("p", facts.join(" · "), { class: "note" }));
    const children = [cover];
    const banner = horizonBanner(current);
    if (banner) children.push(banner);
    children.push(scoreStrip(current.score), ...songsToDraw.map(song => stageSong(current, song, showChair)));
    output.replaceChildren(...children);
    castCSV.href = api.casting(current.plan_id, current.revision, activeSong);
    cueCSV.href = api.cues(current.plan_id, current.revision);
    castCSV.hidden = cueCSV.hidden = false;
    print.disabled = false;
  }

  async function changeComparison() {
    const ticket = ++checking;
    compare.replaceChildren();
    if (!current) return;
    compare.append(node("p", "Comparing editions…", { class: "note" }));
    try {
      const data = await api.compare(current.plan_id, current.revision, Number(against.value));
      if (ticket === checking) compare.replaceChildren(renderComparison(data, program));
    } catch (error) {
      if (ticket === checking) compare.replaceChildren(node("p", error.message, { class: "error" }));
    }
  }

  async function open(id, revision) {
    const ticket = ++opening;
    ++checking;
    disableOutputs();
    if (!id) {
      status(notice, "Choose a published plan.");
      choices(editions, []);
      choices(songs, []);
      return;
    }
    selector.value = id;
    status(notice, "Reading " + id + "…");
    try {
      const snapshot = await api.plan(id);
      const latest = snapshot.withdrawals.length;
      const number = revision ?? latest;
      const run = await api.runbook(id, number);
      if (ticket !== opening) return;
      current = run;
      const options = Array.from({ length: latest + 1 }, (_, value) => [value, edition(value)]).reverse();
      choices(editions, options, number);
      choices(against, options, 0);
      choices(songs, [["", "Entire program"], ...run.songs.map(row => [row.id, row.title])]);
      const excluded = new Set(snapshot.withdrawals.at(-1)?.excluded ?? []);
      const eligible = program.singers.filter(member => !excluded.has(member.id));
      choices(singer, eligible.map(member => [member.id, member.name]));
      withdrawButton.disabled = busy || !eligible.length || number !== latest;
      status(notice, number === latest ? "Viewing the latest edition." : "Viewing a previous edition.");
      element("stage-context").textContent = id + " · " + edition(number);
      element("stage-tools").hidden = false;
      livePanel.hidden = false;
      populateLivePanel(snapshot, number);
      display();
      notes.open(run);
      await changeComparison();
    } catch (error) {
      if (ticket === opening) status(notice, error.message, true);
    }
  }

  selector.addEventListener("change", () => open(selector.value));
  editions.addEventListener("change", () => open(selector.value, Number(editions.value)));
  against.addEventListener("change", changeComparison);
  songs.addEventListener("change", display);
  print.addEventListener("click", () => {
    const closed = [...output.querySelectorAll("details:not([open])")];
    closed.forEach(section => { section.open = true; });
    window.print();
    closed.forEach(section => { section.open = false; });
  });
  form.addEventListener("submit", async event => {
    event.preventDefault();
    if (!current || busy || withdrawButton.disabled || !singer.value) return;
    const id = current.plan_id;
    const affected = singerName(program, singer.value);
    const result = element("withdraw-result");
    if (!window.confirm("Report " + affected + " withdrawn from " + id + "?")) return;
    busy = true;
    withdrawButton.disabled = true;
    status(result, "Checking the revised lineup…");
    try {
      const updated = await api.withdraw(id, singer.value);
      await refreshCatalog();
      if (selector.value === id) await open(id, updated.withdrawals.length);
      status(result, affected + " was withdrawn. " + edition(updated.withdrawals.length) + " is now published.");
    } catch (error) {
      status(result, error.message, true);
      if (error.status === 409 && selector.value === id) {
        await refreshCatalog();
        await open(id);
      }
    } finally {
      busy = false;
      const selected = catalog.find(entry => entry.id === selector.value);
      withdrawButton.disabled = !singer.value || !current || current.revision !== selected?.revisions;
    }
  });
  return { open, setCatalog };
}
