// @vitest-environment node
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { createWorkflowDraftStore, restoreWorkflowDraft, workflowDraftScope, WORKFLOW_DRAFT_TTL_MS, type WorkflowEditorDraft } from "./draft-store";
import { createDraftRepository } from "./draft-records";

function memoryStorage() {
  const data = new Map<string, string>();
  return { data, keys: () => [...data.keys()], getItem: (key: string) => data.get(key) ?? null,
    setItem: (key: string, value: string) => { data.set(key, value); },
    removeItem: (key: string) => { data.delete(key); } };
}

it("keeps drafts and backups usable without secure-context randomUUID", () => {
  const getRandomValues = globalThis.crypto.getRandomValues.bind(globalThis.crypto);
  vi.stubGlobal("crypto", { getRandomValues });
  try {
    const storage = memoryStorage();
    const store = createWorkflowDraftStore(storage);
    expect(store.getState().setEditorDraft("workspace:user:issue", draft())).toBe(true);
    expect(store.getState().backupEditorDraft("workspace:user:issue", draft())).toBe(true);
    const restored = createWorkflowDraftStore(storage);
    expect(restored.getState().editors["workspace:user:issue"]?.name).toBe("Delivery");
    expect(restored.getState().backups["workspace:user:issue"]).toHaveLength(1);
  } finally {
    vi.unstubAllGlobals();
  }
});
const draft = (): WorkflowEditorDraft => ({
  name: "Delivery", projectId: "project", dirty: true, picker: false, expanded: true, templateId: "template",
  documentId: "reference", baseVersion: 4,
  graph: {
    description: "Target branch release/1.4; version v1.4.2",
    nodes: [ { id: "design", title: "Design", description: "Confirm requirements", assignee: { type: "member", id: "confirmed-person" }, position: { x: 12, y: 34 }, issueId: "child", requiresConfirmation: true },
      { id: "build", title: "", description: "", assignee: null, position: { x: 290, y: 0 } } ],
    edges: [{ id: "edge", source: "design", target: "build", kind: "dependency", label: "After confirmation" }],
  },
});
beforeEach(() => { vi.useFakeTimers(); vi.setSystemTime(new Date("2026-10-15T00:00:00Z")); });
afterEach(() => vi.useRealTimers());

it("restores complete edit buffers including confirmed assignees and incomplete nodes after a reload", () => {
  const storage = memoryStorage();
  const key = workflowDraftScope("ws", "alice", "chat:one");
  const first = createWorkflowDraftStore(storage);
  first.getState().setEditorDraft(key, draft());
  const reopened = createWorkflowDraftStore(storage);
  const restored = restoreWorkflowDraft(reopened.getState().editors[key]);
  expect(restored?.graph).toEqual(draft().graph);
  expect(restored).toMatchObject({ name: "Delivery", projectId: "project", templateId: "template", documentId: "reference", baseVersion: 4, dirty: true });
  expect(restored?.expanded).toBe(false);
  const savedAt = reopened.getState().editors[key]!.updatedAt;
  vi.setSystemTime(savedAt + 24 * 60 * 60 * 1000);
  reopened.getState().setEditorDraft(key, restored!);
  expect(reopened.getState().editors[key]!.updatedAt).toBe(savedAt);
});

it("expires after seven days and only renews retention when edits change", () => {
  const storage = memoryStorage(), store = createWorkflowDraftStore(storage);
  const original = Date.now();
  store.getState().setEditorDraft("key", draft());
  vi.setSystemTime(original + WORKFLOW_DRAFT_TTL_MS - 1);
  store.getState().setEditorDraft("key", { ...draft(), expanded: false, picker: true });
  expect(store.getState().editors.key?.updatedAt).toBe(original);
  store.getState().setEditorDraft("key", { ...draft(), name: "Changed" });
  const renewed = store.getState().editors.key!.updatedAt;
  vi.setSystemTime(renewed + WORKFLOW_DRAFT_TTL_MS);
  expect(restoreWorkflowDraft(store.getState().editors.key)).toBeUndefined();
  expect(createWorkflowDraftStore(storage).getState().editors).toEqual({});
});

it("isolates accounts, workspaces and conversations, and clears only the confirmed target", () => {
  const store = createWorkflowDraftStore(memoryStorage());
  const keys = [workflowDraftScope("ws", "alice", "chat:a"), workflowDraftScope("ws", "bob", "chat:a"), workflowDraftScope("other", "alice", "chat:a"), workflowDraftScope("ws", "alice", "chat:b")];
  keys.forEach((key) => store.getState().setEditorDraft(key, draft()));
  store.getState().clearEditorDraft(keys[0]!);
  expect(Object.keys(store.getState().editors)).toEqual(keys.slice(1));
});

it("removes a locally saved buffer without removing the durable server reference pointer", () => {
  const storage = memoryStorage(), store = createWorkflowDraftStore(storage);
  store.getState().setReference("key", "reference");
  store.getState().setEditorDraft("key", draft());
  store.getState().setEditorDraft("key", { ...draft(), dirty: false });
  const reopened = createWorkflowDraftStore(storage);
  expect(reopened.getState().editors.key).toBeUndefined();
  expect(reopened.getState().references.key).toBe("reference");
  const saved = JSON.parse(storage.data.values().next().value!);
  expect(saved).not.toHaveProperty("storageFailed");
});

it("reports persistence failures and keeps edits in memory for retry", () => {
  const storage = memoryStorage();
  let fail = true;
  const store = createWorkflowDraftStore({ ...storage, setItem: (key, value) => {
    if (fail) throw new Error("Storage quota exceeded");
    storage.setItem(key, value);
  } });
  expect(store.getState().setEditorDraft("key", draft())).toBe(false);
  expect(store.getState().storageFailed).toBe(true);
  expect(store.getState().editors.key?.graph).toEqual(draft().graph);
  fail = false;
  expect(store.getState().setEditorDraft("key", draft())).toBe(true);
  expect(createWorkflowDraftStore(storage).getState().editors.key?.graph).toEqual(draft().graph);
});

it("reports read failures without overwriting unreadable device storage", async () => {
  const setItem = vi.fn();
  const store = createWorkflowDraftStore({
    getItem: () => { throw new Error("Storage unavailable"); },
    setItem,
    removeItem: vi.fn(),
  });
  await Promise.resolve();
  expect(store.getState().storageFailed).toBe(true);
  expect(setItem).not.toHaveBeenCalled();
});

it("keeps multiple restore backups for seven days across reload and scopes", () => {
  const storage = memoryStorage(), store = createWorkflowDraftStore(storage);
  store.getState().backupEditorDraft("alice", draft());
  store.getState().backupEditorDraft("alice", { ...draft(), name: "Second", dirty: false });
  store.getState().backupEditorDraft("bob", { ...draft(), name: "Bob" });
  store.getState().clearEditorDraft("alice");
  const restored = createWorkflowDraftStore(storage);
  expect(restored.getState().backups.alice?.map((b) => b.draft.name)).toEqual(["Delivery", "Second"]);
  expect(restored.getState().backups.alice?.[0]?.draft.graph).toEqual(draft().graph);
  expect(restored.getState().backups.bob?.[0]?.draft.name).toBe("Bob");
  vi.advanceTimersByTime(WORKFLOW_DRAFT_TTL_MS);
  expect(createWorkflowDraftStore(storage).getState().backups).toEqual({});
});

it("reports a failed backup without replacing the active edit buffer", () => {
  const storage = memoryStorage();
  const store = createWorkflowDraftStore(storage);
  store.getState().setEditorDraft("key", draft());
  storage.setItem = () => { throw new Error("full"); };
  expect(store.getState().backupEditorDraft("key", { ...draft(), name: "Backup" })).toBe(false);
  expect(store.getState().editors.key?.name).toBe("Delivery");
  expect(store.getState().storageFailed).toBe(true);
});

it("preserves independent scopes written by concurrent editor instances", () => {
  const storage = memoryStorage();
  const a = createWorkflowDraftStore(storage), b = createWorkflowDraftStore(storage);
  a.getState().setEditorDraft("alice:one", draft());
  b.getState().setEditorDraft("alice:two", { ...draft(), name: "Second" });
  const restored = createWorkflowDraftStore(storage).getState();
  expect(restored.editors["alice:one"]?.name).toBe("Delivery");
  expect(restored.editors["alice:two"]?.name).toBe("Second");
});

it("retains the competing same-scope edit as a recoverable backup", () => {
  const storage = memoryStorage();
  const a = createWorkflowDraftStore(storage), b = createWorkflowDraftStore(storage);
  a.getState().setEditorDraft("same", draft());
  b.getState().setEditorDraft("same", { ...draft(), name: "Second" });
  const restored = createWorkflowDraftStore(storage).getState();
  expect([restored.editors.same?.name, ...(restored.backups.same ?? []).map((backup) => backup.draft.name)]).toEqual(expect.arrayContaining(["Second", "Delivery"]));
});

it("keeps another writer's unsaved editor recoverable after a competing clear", () => {
  const storage = memoryStorage();
  const a = createWorkflowDraftStore(storage), b = createWorkflowDraftStore(storage);
  a.getState().setEditorDraft("same", draft());
  b.getState().clearEditorDraft("same");
  const restored = createWorkflowDraftStore(storage).getState();
  expect([restored.editors.same?.name, ...(restored.backups.same ?? []).map((backup) => backup.draft.name)]).toContain("Delivery");
});

it("isolates a corrupt scoped record from healthy drafts", () => {
  const storage = memoryStorage();
  createWorkflowDraftStore(storage).getState().setEditorDraft("healthy", draft());
  storage.setItem("multica_seeyon_workflow_drafts:v2:broken", "{");
  const reopened = createWorkflowDraftStore(storage);
  expect(reopened.getState().editors.healthy?.name).toBe("Delivery");
  expect(reopened.getState().setEditorDraft("another", draft())).toBe(true);
});

it("observes external scoped writes through the adapter subscription", () => {
  const storage = memoryStorage();
  let notify: (key:string) => void = () => {};
  const observer = createWorkflowDraftStore({...storage,subscribe:(listener) => {notify=listener; return () => {};}});
  createWorkflowDraftStore(storage).getState().setEditorDraft("external", draft());
  notify([...storage.data.keys()][0]!);
  expect(observer.getState().editors.external?.name).toBe("Delivery");
});

it("does not claim an asynchronous write is durable", () => {
  const storage = memoryStorage();
  const store = createWorkflowDraftStore({...storage,setItem:() => Promise.resolve()});
  expect(store.getState().setEditorDraft("key", draft())).toBe(false);
  expect(store.getState().storageFailed).toBe(true);
});

it("preserves both concurrent writers even when both read the same empty snapshot", () => {
  const storage=memoryStorage();
  const isolatedSnapshot={...storage,keys:() => []};
  const a=createWorkflowDraftStore(isolatedSnapshot),b=createWorkflowDraftStore(isolatedSnapshot);
  a.getState().setEditorDraft("same",{...draft(),name:"First writer"});
  b.getState().setEditorDraft("same",{...draft(),name:"Second writer"});
  const restored=createWorkflowDraftStore(storage).getState();
  const names=[restored.editors.same?.name,...(restored.backups.same ?? []).map((entry)=>entry.draft.name)];
  expect(names).toContain("First writer");
  expect(names).toContain("Second writer");
});

it("bounds explicit disk backups while retaining live writer drafts", () => {
  const storage=memoryStorage(), store=createWorkflowDraftStore(storage);
  store.getState().setEditorDraft("same",draft());
  for(let index=0;index<25;index++) store.getState().backupEditorDraft("same",{...draft(),name:`Backup ${index}`});
  const restored=createWorkflowDraftStore(storage).getState();
  expect(restored.backups.same).toHaveLength(20);
  expect([...storage.data.keys()].filter((key)=>key.includes(":backup:"))).toHaveLength(20);
  expect(restored.editors.same?.name).toBe("Delivery");
});

it("flushes an old workspace scope after navigation without changing its storage namespace", async () => {
  const {setCurrentWorkspace}=await import("../../platform/workspace-storage");
  const storage=memoryStorage(),store=createWorkflowDraftStore(storage);
  const original=workflowDraftScope("original-ws","alice","chat:one");
  setCurrentWorkspace("original-slug","original-ws");
  const delayedFlush=()=>store.getState().setEditorDraft(original,draft());
  setCurrentWorkspace("next-slug","next-ws");
  expect(delayedFlush()).toBe(true);
  setCurrentWorkspace("original-slug","original-ws");
  expect(createWorkflowDraftStore(storage).getState().editors[original]?.name).toBe("Delivery");
  expect([...storage.data.keys()].every((key)=>!key.endsWith(":next-slug"))).toBe(true);
  setCurrentWorkspace(null,null);
});

it("recovers older slug-suffixed records and legacy whole-store drafts by their immutable scopes", () => {
  const storage=memoryStorage();
  const old=workflowDraftScope("old-ws","alice","chat:one");
  const editor={...draft(),updatedAt:Date.now()};
  storage.setItem("multica_seeyon_workflow_drafts:old-slug",JSON.stringify({state:{editors:{[old]:editor},references:{[old]:"reference"},backups:{}}}));
  const v2=workflowDraftScope("another-ws","alice","chat:two");
  storage.setItem("multica_seeyon_workflow_drafts:v2:old-scoped-key:editor:writer:another-slug",JSON.stringify({scope:v2,kind:"editor",sequence:1,writer:"old-writer",editor}));
  const reopened=createWorkflowDraftStore(storage).getState();
  expect(reopened.editors[old]?.name).toBe("Delivery");
  expect(reopened.references[old]).toBe("reference");
  expect(reopened.editors[v2]?.name).toBe("Delivery");
});

it("compacts sequential reload edits without inventing concurrent backups", () => {
  const storage=memoryStorage();
  for(let index=0;index<40;index++) {
    const store=createWorkflowDraftStore(storage);
    store.getState().setEditorDraft("reload",{...draft(),name:`Reload ${index}`});
  }
  const restored=createWorkflowDraftStore(storage).getState();
  expect(restored.editors.reload?.name).toBe("Reload 39");
  expect(restored.backups.reload ?? []).toEqual([]);
  expect(storage.data.size).toBe(1);
});

it("preserves a concurrent write between cleanup's revision check and deletion", () => {
  const storage = memoryStorage();
  let beforeRemove: ((key: string) => void) | undefined;
  const adapter = { ...storage, removeItem: (key: string) => {
    const interleave = beforeRemove;
    beforeRemove = undefined;
    interleave?.(key);
    storage.removeItem(key);
  } };
  const content = (name: string) => ({ editor: { ...draft(), name, updatedAt: Date.now() } });
  const second = createDraftRepository(adapter);
  const base = second.write("shared", "second", "editor", content("Base"), {});
  const first = createDraftRepository(adapter);
  const observed = first.baseline("shared");
  beforeRemove = (key) => {
    if (key === base.key) second.write("shared", "second", "editor", content("Concurrent second edit"), { [base.key]: base.revision });
  };
  first.write("shared", "first", "editor", content("First edit"), observed);
  const recovered = createDraftRepository(storage).snapshot("shared");
  expect([recovered.editor?.name, ...recovered.backups.map((backup) => backup.draft.name)])
    .toEqual(expect.arrayContaining(["First edit", "Concurrent second edit"]));
});

it("never removes a legacy source that an older tab can still update", () => {
  const storage = memoryStorage();
  const legacy = "multica_seeyon_workflow_drafts:mutable-legacy";
  const saved = (name: string) => JSON.stringify({ state: { editors: { shared: { ...draft(), name, updatedAt: Date.now() } } } });
  storage.setItem(legacy, saved("Legacy base"));
  const remove = vi.fn((key: string) => {
    if (key === legacy) storage.setItem(legacy, saved("New legacy edit"));
    storage.removeItem(key);
  });
  const store = createWorkflowDraftStore({ ...storage, removeItem: remove });
  expect(remove).not.toHaveBeenCalledWith(legacy);
  storage.setItem(legacy, saved("New legacy edit"));
  store.persist.rehydrate();
  expect(store.getState().editors.shared?.name).toBe("New legacy edit");
});

it("keeps a truly overlapping writer even after the other tab replaced its observed revision",()=>{
  const storage=memoryStorage();
  const first=createWorkflowDraftStore(storage);
  first.getState().setEditorDraft("same",{...draft(),name:"Base"});
  const second=createWorkflowDraftStore(storage);
  const firstSession=first.getState().beginEditorSession("same");
  const secondSession=second.getState().beginEditorSession("same");
  second.getState().setEditorDraft("same",{...draft(),name:"Beta"},secondSession);
  first.getState().setEditorDraft("same",{...draft(),name:"Alpha"},firstSession);
  const reopened=createWorkflowDraftStore(storage);
  const names=[reopened.getState().editors.same?.name,...(reopened.getState().backups.same ?? []).map((backup)=>backup.draft.name)];
  expect(names).toEqual(expect.arrayContaining(["Alpha","Beta"]));
  reopened.getState().setEditorDraft("same",{...draft(),name:"Gamma"});
  const next=createWorkflowDraftStore(storage).getState();
  expect(next.backups.same?.length).toBeGreaterThan(0);
});

it("normal writes do not enumerate or parse every other scope",()=>{
  const storage=memoryStorage();
  for(let index=0;index<30;index++)createWorkflowDraftStore(storage).getState().setEditorDraft(`other-${index}`,draft());
  const keys=vi.fn(storage.keys);
  const get=vi.fn(storage.getItem);
  const store=createWorkflowDraftStore({...storage,keys,getItem:get});
  keys.mockClear();get.mockClear();
  store.getState().setEditorDraft("target",draft());
  store.getState().setEditorDraft("target",{...draft(),name:"Next"});
  expect(keys).not.toHaveBeenCalled();
  expect(get.mock.calls.every(([key])=>key.includes(encodeURIComponent("target")))).toBe(true);
});

it("keeps the legacy source and retries a failed migration without claiming success",()=>{
  const storage=memoryStorage();
  const legacy="multica_seeyon_workflow_drafts:old-slug";
  const raw=JSON.stringify({state:{editors:{legacy:{...draft(),updatedAt:Date.now()}},references:{},backups:{}}});
  storage.setItem(legacy,raw);
  let fail=true;
  const store=createWorkflowDraftStore({...storage,setItem:(key,value)=>{if(fail && key.includes(":v3:"))throw new Error("quota");storage.setItem(key,value);}});
  expect(store.getState().storageFailed).toBe(true);
  expect(storage.getItem(legacy)).toBe(raw);
  fail=false;store.persist.rehydrate();
  expect(store.getState().editors.legacy?.name).toBe("Delivery");
  expect(storage.getItem(legacy)).toBe(raw);
});

it("keeps both modern edits and a mixed-version legacy update that races migration",()=>{
  const storage=memoryStorage();
  const legacy="multica_seeyon_workflow_drafts:old-slug";
  const saved=(name:string)=>JSON.stringify({state:{editors:{same:{...draft(),name,updatedAt:Date.now()}},references:{},backups:{}}});
  storage.setItem(legacy,saved("Legacy base"));
  let race=true;
  const adapter={...storage,setItem:(key:string,value:string)=>{
    storage.setItem(key,value);
    if(race && key.includes(":v3:")){race=false;storage.setItem(legacy,saved("Legacy concurrent"));}
  }};
  const store=createWorkflowDraftStore(adapter);
  expect(storage.getItem(legacy)).not.toBeNull();
  store.getState().setEditorDraft("same",{...draft(),name:"Modern edit"});
  store.persist.rehydrate();
  const names=[store.getState().editors.same?.name,...(store.getState().backups.same ?? []).map((backup)=>backup.draft.name)];
  expect(names).toEqual(expect.arrayContaining(["Modern edit","Legacy concurrent"]));
  expect(storage.getItem(legacy)).toBe(saved("Legacy concurrent"));
});

it("retains observed mutable v3 history without resurrecting it on sequential reloads", () => {
  const storage = memoryStorage();
  const key = "multica_seeyon_workflow_drafts:v3:shared:editor:old-writer";
  const original = JSON.stringify({ scope: "shared", kind: "editor", revision: "old", replaces: {}, updatedAt: Date.now(), editor: { ...draft(), name: "Old v3 draft", updatedAt: Date.now() } });
  storage.setItem(key, original);
  for (let index = 0; index < 40; index++) {
    const store = createWorkflowDraftStore(storage);
    store.getState().setEditorDraft("shared", { ...draft(), name: `Edit ${index}` });
    expect(store.getState().backups.shared ?? []).toEqual([]);
  }
  const restored = createWorkflowDraftStore(storage).getState();
  expect(restored.editors.shared?.name).toBe("Edit 39");
  expect(restored.backups.shared ?? []).toEqual([]);
  expect(storage.getItem(key)).toBe(original);
  expect(storage.data.size).toBe(2);
  for (const value of storage.data.values()) expect(Object.keys(JSON.parse(value).replaces)).toHaveLength(JSON.parse(value).revision === "old" ? 0 : 2);
});

it("keeps a mutable v3 update made while a newer client cleans its observed predecessor", () => {
  const storage = memoryStorage();
  const key = "multica_seeyon_workflow_drafts:v3:shared:editor:old-writer";
  const record = (revision: string, name: string) => JSON.stringify({ scope: "shared", kind: "editor", revision, replaces: {}, updatedAt: Date.now(), editor: { ...draft(), name, updatedAt: Date.now() } });
  storage.setItem(key, record("old", "Old v3 draft"));
  let interleave = true;
  const store = createWorkflowDraftStore({ ...storage, setItem: (nextKey, value) => {
    storage.setItem(nextKey, value);
    if (interleave && nextKey !== key) {
      interleave = false;
      storage.setItem(key, record("new", "Concurrent old-client edit"));
    }
  } });
  store.getState().setEditorDraft("shared", { ...draft(), name: "Modern edit" });
  const restored = createWorkflowDraftStore(storage).getState();
  expect([restored.editors.shared?.name, ...(restored.backups.shared ?? []).map((backup) => backup.draft.name)])
    .toEqual(expect.arrayContaining(["Modern edit", "Concurrent old-client edit"]));
  expect(JSON.parse(storage.getItem(key)!).revision).toBe("new");
});

it("bounds causal metadata across frequent edits and expires immutable records", () => {
  const storage = memoryStorage();
  const store = createWorkflowDraftStore(storage);
  for (let index = 0; index < 200; index++) store.getState().setEditorDraft("frequent", { ...draft(), name: `Edit ${index}` });
  expect(storage.data.size).toBe(1);
  expect(Object.keys(JSON.parse([...storage.data.values()][0]!).replaces)).toHaveLength(1);
  vi.advanceTimersByTime(WORKFLOW_DRAFT_TTL_MS);
  expect(createWorkflowDraftStore(storage).getState().editors).toEqual({});
  expect(storage.data.size).toBe(0);
});

it("does not remigrate consumed legacy content or create reload backups", () => {
  const storage = memoryStorage();
  const legacy = "multica_seeyon_workflow_drafts:legacy-repeat";
  const raw = JSON.stringify({ state: { editors: { shared: { ...draft(), updatedAt: Date.now() } } } });
  storage.setItem(legacy, raw);
  for (let index = 0; index < 40; index++) {
    const store = createWorkflowDraftStore(storage);
    store.getState().setEditorDraft("shared", { ...draft(), name: `Modern ${index}` });
    expect(store.getState().backups.shared ?? []).toEqual([]);
  }
  expect(storage.data.size).toBe(3);
  vi.advanceTimersByTime(WORKFLOW_DRAFT_TTL_MS);
  const restored = createWorkflowDraftStore(storage).getState();
  expect(restored.editors).toEqual({});
  expect(restored.backups).toEqual({});
  expect(storage.getItem(legacy)).toBe(raw);
  expect(storage.data.size).toBe(2);
});

it("does not resurrect a consumed legacy scope when an older tab changes another scope", () => {
  const storage = memoryStorage();
  const legacy = "multica_seeyon_workflow_drafts:two-scopes";
  const entry = (name: string) => ({ ...draft(), name, updatedAt: Date.now() });
  const saved = (second: string) => JSON.stringify({ state: { editors: { first: entry("First"), second: entry(second) } } });
  storage.setItem(legacy, saved("Second"));
  const store = createWorkflowDraftStore(storage);
  store.getState().clearEditorDraft("first");
  storage.setItem(legacy, saved("Updated second"));
  store.persist.rehydrate();
  expect(store.getState().editors.first).toBeUndefined();
  expect(store.getState().backups.first ?? []).toEqual([]);
  expect(store.getState().editors.second?.name).toBe("Updated second");
});

it("retains unknown legacy state rather than deleting mixed-version data",()=>{
  const storage=memoryStorage();
  const legacy="multica_seeyon_workflow_drafts:future";
  const raw=JSON.stringify({state:{editors:{known:{...draft(),updatedAt:Date.now()}},references:{},backups:{},futureEditorMetadata:{keep:"intact"}}});
  storage.setItem(legacy,raw);
  const store=createWorkflowDraftStore(storage);
  expect(store.getState().editors.known?.name).toBe("Delivery");
  store.getState().setEditorDraft("known",{...draft(),name:"New edit"});
  store.persist.rehydrate();
  expect(store.getState().editors.known?.name).toBe("New edit");
  expect(storage.getItem(legacy)).toBe(raw);
  expect(store.getState().backups.known ?? []).toEqual([]);
});
