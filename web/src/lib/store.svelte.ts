// Global reactive app state, kept in sync with the backend via SSE.
import { api, type Account, type Job, type Preset, type Settings } from './api';
import { i18n } from './i18n/index.svelte';
import { setTheme } from './theme';

class AppState {
  settings = $state<Settings | null>(null);
  accounts = $state<Account[]>([]);
  presets = $state<Preset[]>([]);
  jobs = $state<Record<string, Job>>({});
  connected = $state(true);
  loaded = $state(false);
  /** Bumped whenever folder data may have changed (e.g. discovery finished). */
  folderVersion = $state(0);

  private es: EventSource | null = null;
  private lastEvent = 0;
  private watchdog: ReturnType<typeof setInterval> | null = null;

  async init() {
    const [settings, accounts, presets] = await Promise.all([api.settings(), api.accounts(), api.providers()]);
    this.applySettings(settings);
    this.accounts = accounts;
    this.presets = presets;
    this.loaded = true;
    this.connect();
  }

  applySettings(s: Settings) {
    this.settings = s;
    i18n.lang = s.resolvedLanguage;
    setTheme(s.theme);
  }

  async reloadAccounts() {
    this.accounts = await api.accounts();
  }

  /** The newest job of an account (running or recently finished), optionally of certain kinds. */
  jobFor(accountId: string, kinds?: Job['kind'][]): Job | undefined {
    let best: Job | undefined;
    for (const j of Object.values(this.jobs)) {
      if (j.accountId !== accountId) continue;
      if (kinds && !kinds.includes(j.kind)) continue;
      if (!best || j.startedAt > best.startedAt) best = j;
    }
    return best;
  }

  /** Closes the event stream (hot reload replaces this instance). */
  dispose() {
    this.es?.close();
    this.es = null;
    if (this.watchdog) clearInterval(this.watchdog);
    this.watchdog = null;
  }

  private connect() {
    this.es?.close();
    const es = new EventSource('/api/events');
    this.es = es;
    this.lastEvent = Date.now();
    const seen = () => (this.lastEvent = Date.now());
    es.addEventListener('ping', seen);
    es.addEventListener('message', seen);

    // The server pings every 5 s. Silence means the stream is dead without
    // the browser noticing (laptop sleep, half-open TCP, dev proxy).
    if (!this.watchdog) {
      this.watchdog = setInterval(() => {
        if (this.es && Date.now() - this.lastEvent > 12_000) {
          this.connected = false;
          this.connect();
        }
      }, 3000);
    }

    es.addEventListener('hello', (e) => {
      seen();
      const data = JSON.parse((e as MessageEvent).data) as { jobs: Job[] };
      const map: Record<string, Job> = {};
      for (const j of data.jobs) map[j.id] = j;
      this.jobs = map;
      this.connected = true;
      // (Re)connected – e.g. after sleep or a backend restart, during which
      // events were missed: refresh everything.
      void this.reloadAccounts();
      void api.settings().then((s) => this.applySettings(s));
      this.folderVersion++;
    });
    es.addEventListener('job', (e) => {
      seen();
      const { job } = JSON.parse((e as MessageEvent).data) as { job: Job };
      const prev = this.jobs[job.id];
      this.jobs[job.id] = job;
      if (job.state !== 'running' && prev?.state === 'running') {
        this.folderVersion++;
        void this.reloadAccounts();
      }
    });
    es.addEventListener('accounts', () => {
      seen();
      void this.reloadAccounts();
    });
    es.addEventListener('settings', () => {
      seen();
      void api.settings().then((s) => this.applySettings(s));
    });
    es.onerror = () => {
      this.connected = false;
      // EventSource retries by itself only after network errors. An HTTP
      // error (e.g. 502 from a proxy while the backend restarts) closes it
      // for good, so reconnect manually.
      if (es.readyState === EventSource.CLOSED && this.es === es) {
        setTimeout(() => {
          if (this.es === es) this.connect();
        }, 1000);
      }
    };
  }
}

// Dev mode: a hot reload re-runs this module and creates a new store. The
// old one must close its event stream, or each reload leaks a connection
// until the browser's limit per host (6) is used up and every request hangs.
// (Vite's dispose() only runs for the module accepting the update, which is
// a component, not this one – hence the global handle.)
const hot = globalThis as { __mailarchiveApp?: AppState };
if (import.meta.hot) hot.__mailarchiveApp?.dispose();

export const app = new AppState();
if (import.meta.hot) hot.__mailarchiveApp = app;
