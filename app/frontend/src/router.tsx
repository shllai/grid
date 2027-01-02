import {
  createRouter,
  createRootRoute,
  createRoute,
  redirect,
  useRouterState,
} from "@tanstack/react-router";
import { lazy } from "react";
import { RootWrapper, AppLayout } from "@/app";
import { GridV2ShellEntry } from "@/components/grid/v2/grid-v2-entry";
import { NotFoundPage } from "@/components/not-found-page";
import { isCanonicalTabPath, isValidTabId } from "@/types/grid-v2";

const PlanPage = lazy(() =>
  import("@/components/plan/plan-page").then((m) => ({ default: m.PlanPage })),
);

// Eagerly imported because `/` is the unified home view — avoids a Suspense
// blank frame (and missing footer / sidebar handler) on cold boot.
const GridWorkspacePage = GridV2ShellEntry;

// The control gallery is a DEV-harness route, never a product page: the lazy
// import and the route below exist only under import.meta.env.DEV, so the prod
// build dead-code-eliminates both and serves no gallery route (the route table
// falls through to Not Found).
const ControlGalleryPage = import.meta.env.DEV
  ? lazy(() =>
      import("@/components/control-gallery").then((m) => ({ default: m.ControlGalleryPage })),
    )
  : null;

const GridTerminalHarnessPage = import.meta.env.DEV
  ? lazy(() =>
      import("@/components/grid-terminal/grid-terminal-harness").then((m) => ({
        default: m.GridTerminalHarnessPage,
      })),
    )
  : null;

const GridV2HarnessPage = import.meta.env.DEV
  ? lazy(() =>
      import("@/components/grid/v2/grid-v2-entry").then((m) => ({
        default: m.GridV2HarnessPage,
      })),
    )
  : null;

import { validateAppLayoutSearch } from "@/lib/settings-address";

export { NotFoundPage };

const rootRoute = createRootRoute({
  component: RootWrapper,
});

// Pathless layout route (260707-4vq2): hosts the persistent TopBar chrome via
// `AppLayout` and uniformly parents every page route below. Because it carries
// no `path`, it adds a stable middle match to EVERY route's chain
// (`[root, app-layout, <leaf>]`) without touching any URL — so `AppLayout` (and
// the single TopBar it mounts) is never remounted across navigation, which is
// what makes the bar persist in place. `id` (not `path`) is how tanstack-router
// names a pathless layout route.
//
// `notFoundComponent` lives HERE (not on the root route) so an unmatched path
// renders `NotFoundPage` inside `AppLayout`'s `<Outlet>` — i.e. BELOW the
// persistent TopBar (R10), where the route-derived mode falls back to the
// minimal `host`-like heading.
const appLayoutRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: "app-layout",
  component: AppLayout,
  notFoundComponent: NotFoundPage,
  validateSearch: validateAppLayoutSearch,
});

const indexRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: "/",
  component: GridWorkspacePage,
});

const planRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: "/plan/$id",
  parseParams: (params) => ({ id: params.id }),
  component: PlanPage,
});

const workspaceIndexRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: "/workspace",
  component: GridWorkspacePage,
});

const workspaceDetailRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: "/workspace/$workspace",
  parseParams: (params) => ({ workspace: params.workspace }),
  component: GridWorkspacePage,
});

function WorkspaceTabRoute() {
  const { workspace, tab } = workspaceTabRoute.useParams();
  return (
    <GridWorkspacePage
      initialHostId={workspace}
      initialTabId={isValidTabId(tab) ? tab : undefined}
    />
  );
}

const workspaceTabRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: "/workspace/$workspace/$tab",
  parseParams: (params) => ({ workspace: params.workspace, tab: params.tab }),
  component: WorkspaceTabRoute,
});

function CanonicalTabRoute() {
  const { tab } = canonicalTabRoute.useParams();
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  if (!isValidTabId(tab) || !isCanonicalTabPath(pathname)) {
    return <NotFoundPage />;
  }
  return <GridWorkspacePage initialTabId={tab} />;
}

const canonicalTabRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: "/$tab",
  parseParams: (params) => ({ tab: params.tab }),
  component: CanonicalTabRoute,
});

const gridIndexRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: "/grid",
  beforeLoad: ({ location }) => {
    throw redirect({
      to: "/workspace",
      search: location.search,
      hash: location.hash || undefined,
      replace: true,
    });
  },
});

const gridWorkspaceRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: "/grid/$workspace",
  parseParams: (params) => ({ workspace: params.workspace }),
  beforeLoad: ({ params, location }) => {
    throw redirect({
      to: "/workspace/$workspace",
      params: { workspace: params.workspace },
      search: location.search,
      hash: location.hash || undefined,
      replace: true,
    });
  },
});

const gridTabRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: "/grid/$workspace/$tab",
  parseParams: (params) => ({ workspace: params.workspace, tab: params.tab }),
  beforeLoad: ({ params, location }) => {
    throw redirect({
      to: "/workspace/$workspace/$tab",
      params: { workspace: params.workspace, tab: params.tab },
      search: location.search,
      hash: location.hash || undefined,
      replace: true,
    });
  },
});

// Dev-only harness route; `ControlGalleryPage` is null in prod builds, so the
// route registers only where the page exists.
const controlGalleryRoute = ControlGalleryPage
  ? createRoute({
      getParentRoute: () => appLayoutRoute,
      path: "/__controls",
      component: ControlGalleryPage,
    })
  : null;

const gridTerminalHarnessRoute = GridTerminalHarnessPage
  ? createRoute({
      getParentRoute: () => appLayoutRoute,
      path: "/__grid-terminal",
      component: GridTerminalHarnessPage,
    })
  : null;

const gridV2HarnessRoute = GridV2HarnessPage
  ? createRoute({
      getParentRoute: () => appLayoutRoute,
      path: "/__grid-v2",
      component: GridV2HarnessPage,
    })
  : null;

// Catch-all splat route inside `appLayoutRoute` so unmatched URLs (including
// retired `/<server>` and `/<server>/<window>` paths) render `NotFoundPage`
// inside `AppLayout` below the persistent `TopBar`, rather than falling back to
// TanStack Router's bare `__root__` not-found screen.
const notFoundSplatRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: "/$",
  component: NotFoundPage,
});

// Canonical page names (spoken/doc vocabulary — see docs/memory/grid/ui/routes-and-shell.md):
//   /                           → Grid         (GridWorkspacePage — unified multi-host Grid shell home)
//   /workspace                  → Grid         (GridWorkspacePage — mixed-surface Grid home)
//   /workspace/$workspace       → Grid         (GridWorkspacePage — single Grid workspace)
//   /workspace/$workspace/$tab  → Grid         (GridWorkspacePage — specific Grid tab;
//                                               /grid* routes redirect here with replace)
//   /plan/$id                   → Plan         (PlanPage — Linear Project DAG & policy)
//   not-found fallback          → Not Found    (NotFoundPage — rendered below the
//                                               persistent TopBar via notFoundSplatRoute / appLayoutRoute)
const routeTree = rootRoute.addChildren([
  appLayoutRoute.addChildren([
    indexRoute,
    planRoute,
    workspaceIndexRoute,
    workspaceDetailRoute,
    workspaceTabRoute,
    canonicalTabRoute,
    gridIndexRoute,
    gridWorkspaceRoute,
    gridTabRoute,
    ...(controlGalleryRoute ? [controlGalleryRoute] : []),
    ...(gridTerminalHarnessRoute ? [gridTerminalHarnessRoute] : []),
    ...(gridV2HarnessRoute ? [gridV2HarnessRoute] : []),
    notFoundSplatRoute,
  ]),
]);

export const router = createRouter({ routeTree });

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
