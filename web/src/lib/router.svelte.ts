// Minimal hash router: the browser's back button and reloads keep the
// current screen (#/mailbox/<id>/search?q=…&msg=12), without a router
// dependency.

export type MailboxTab = 'overview' | 'search' | 'statistics' | 'export' | 'connection';
export const mailboxTabs: MailboxTab[] = ['overview', 'search', 'statistics', 'export', 'connection'];

export type Route =
  | { name: 'home' }
  | { name: 'settings' }
  | { name: 'mailbox'; id: string; tab: MailboxTab; params: URLSearchParams };

function parse(hash: string): Route {
  const raw = hash.replace(/^#\/?/, '');
  const [path, query = ''] = raw.split('?', 2);
  const parts = path.split('/').filter(Boolean).map(decodeURIComponent);
  if (parts[0] === 'settings') return { name: 'settings' };
  if (parts[0] === 'mailbox' && parts[1]) {
    const tab = mailboxTabs.includes(parts[2] as MailboxTab) ? (parts[2] as MailboxTab) : 'overview';
    return { name: 'mailbox', id: parts[1], tab, params: new URLSearchParams(query) };
  }
  return { name: 'home' };
}

type RouteInput =
  | { name: 'home' }
  | { name: 'settings' }
  | { name: 'mailbox'; id: string; tab: MailboxTab; params?: URLSearchParams };

export function href(r: RouteInput): string {
  switch (r.name) {
    case 'settings':
      return '#/settings';
    case 'mailbox': {
      const q = r.params?.toString();
      return `#/mailbox/${encodeURIComponent(r.id)}${r.tab === 'overview' ? '' : `/${r.tab}`}${q ? `?${q}` : ''}`;
    }
    default:
      return '#/';
  }
}

class Router {
  route = $state<Route>(parse(location.hash));

  constructor() {
    addEventListener('hashchange', () => {
      const prev = this.route;
      this.route = parse(location.hash);
      // Only scroll to top when the screen changes, not on filter updates.
      if (prev.name !== this.route.name || (prev.name === 'mailbox' && this.route.name === 'mailbox' && prev.tab !== this.route.tab)) {
        scrollTo({ top: 0 });
      }
    });
  }

  go(r: RouteInput) {
    location.hash = href(r);
  }

  /** Update the URL without a history entry (live filters, selection). */
  replace(r: RouteInput) {
    history.replaceState(null, '', href(r));
    this.route = parse(location.hash);
  }
}

export const router = new Router();
