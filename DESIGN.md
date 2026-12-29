# Envoy UI design contract

This file is the source of truth for composing HTML UI in TRISA Envoy. Compiled Dashkit CSS and JS provide styles and behavior. This file encodes required markup, which layout shell to use, and when a pattern is appropriate.

Follow this file even when Dashkit HTML demos, SCSS, and docs are unavailable. Prefer the markup already used in `pkg/web/templates` when it matches a contract below. Shells already emit page chrome; new screens fill template blocks.

## 1. Constraints

- The compliance UI uses **Dashkit 2.3.0** on **Bootstrap 5.3.2**.
- Use the Dashkit class names shipped in this repo. Older Dashkit 2.2 / Bootstrap 5.2 names and generic admin-theme classes are out of contract.
- Use compiled CSS as a validator (“does this class exist?”). Pick the variant from the contracts in this file.
- Server-rendered Go templates plus HTMX are the application architecture. New screens extend `pkg/web/templates`.
- Shared `<head>` and scripts live in `components/head.html` and `components/body.html`. Page CSS goes in `appstyle`. Page scripts go in `appcode`.
- Theme JS initializes plugins from data attributes on first paint. HTMX swaps happen after that, so injected markup re-inits List.js, Choices, Flatpickr, and tooltips in `htmx:afterSettle`.
- CSS font and mask URLs are relative to the CSS file (`../fonts`, `../img`). Keep fonts and masks next to the compiled CSS.
- The OpenAPI reference at `/v1/docs` is a Scalar page. Keep Scalar styling on that page.

## 2. Core rules

1. Use predetermined Dashkit / Bootstrap 5.3 variants that exist in `theme.bundle.css`.
2. Keep component appearance on theme classes. Layout and spacing use Bootstrap utilities (`row`, `col-*`, `d-flex`, `mb-3`, `me-2`, `ms-n2`, `gap-2`).
3. Use semantic theme colors (`primary`, `success`, `danger`, `bg-*-subtle`, `text-bg-*`, `text-muted`, `text-body-secondary`, `text-gray-*`). Keep hex out of component chrome.
4. Icons are Feather **font** icons: `<i class="fe fe-search"></i>` or `<span class="fe fe-search"></span>`. Always pair `fe` with `fe-{name}`. They render from CSS.
5. Keep one UI library. Tailwind, shadcn, Lucide, Heroicons, Bootstrap Icons, Font Awesome, and a second component kit are out of contract.
6. Match the nested markup in this file. A root class alone is not enough for cards, avatars, headers, tables-in-cards, input groups, and list pages.
7. Mutating actions are hidden for view-only users with `IsViewOnly`. Hide edit tabs with `CanEdit` / `IsViewOnly`.

Allowed inline style:

- Progress bar width: `style="width: 32%"` plus `aria-valuenow`.
- Illustration or QR sizing such as `style="max-width: 182px"`.
- Truncation bounds on wide identity columns, for example `style="max-width: 212px"` with `text-truncate`.
- Background **images** on cover/hero utilities when a real image URL is required.

Dashkit 2.3 uses Bootstrap 5.3 subtle tokens (`bg-primary-subtle`, `text-bg-secondary-subtle`). Older `*-soft`, `badge-soft`, and `alert-soft` utilities are out of contract.

## 3. Foundations

### Type and copy

- Family: **Cerebri Sans**, then `sans-serif`. Additional webfonts stay out of the UI.
- Supporting copy is usually `text-body-secondary`. `text-muted` and `text-secondary` also appear. Login uses `text-muted`; other auth pages use `text-body-secondary`.
- Uppercase labels: `text-uppercase text-muted` (often on `h6`).
- Page titles are `h1.header-title`.
- Identifiers, travel addresses, and UUIDs use `font-monospace`.
- Empty values render as `&mdash;`.
- Common spacing in this app: `mb-1`, `mb-3`, `mb-4`, `mb-5`, `me-2`, `ms-2`, `mt-md-5`, `mt-n1`, `ms-n2`, `py-6`.

### Color

| Token | Role |
| --- | --- |
| `primary` | Main actions, active tabs, links, review status |
| `secondary` | Muted chrome, archive, unspecified |
| `success` | Accepted / completed |
| `info` | Pending |
| `warning` | Repair, archive confirmation |
| `danger` | Reject, delete, errors |
| `light` | Light surface, draft status |
| `dark` | Dark surface / body text |

Subtle fills: `bg-*-subtle` and `text-bg-*-subtle`. Surfaces: `.card` for panels, `bg-auth` for auth and error pages, `bg-lighter` for extra light fill.

This app ships the **light** stylesheet only. The sidebar wraps itself in an empty `data-bs-theme` attribute. A runtime theme toggle needs a shipped dark stylesheet and switcher.

### Icons and theme utilities

```html
<i class="fe fe-search"></i>
<span class="fe fe-bell"></span>
```

- Button with icon + label: `<i class="fe fe-sliders me-1"></i> Filter`.
- Icon-only back control: `btn btn-white lift` containing `fe-arrow-left`.
- Help icons use `has-tooltip` plus Bootstrap tooltip attributes. Add the `has-tooltip` cursor rule in page `appstyle` where needed.
- Transfer direction: `fe-download` incoming, `fe-upload` outgoing.

Theme utilities used here: `lift`, `lift-lg`, `bg-cover`, `bg-lighter`, `bg-auth`, `text-gray-*`, `border-top-2`. `has-tooltip` is an app helper defined in page `appstyle`.

## 4. Template shells

Templates live under `pkg/web/templates`. Each page is parsed with its layout directory’s root templates, so `{{ template "page.html" . }}` on a Sunrise screen resolves to `sunrise/page.html`, and the same call on an authenticated detail screen resolves to `pages/page.html`.

| Shell | File | Used for | Blocks authors fill |
| --- | --- | --- | --- |
| Authenticated list | `dashboard/dashboard.html` | Collection pages | `title`, `pretitle`, `pagetitle`, `header-actions`, `tabs`, `modals`, `main`, `appcode`; optional `htmxConfig`, `appstyle` |
| Authenticated detail | `pages/page.html` | Detail, edit, send, settings, profile | Same as list, plus `alerts`. Use `page-content` when the page replaces the default header |
| Auth | `auth/auth.html` | Login and password reset | `title`, `auth`; optional `alerts`, `container` |
| Error | `errors/error.html` | 404 / 405 / 500 | `errorimage`, `preheading`, `heading`, `subheading`, `action`; optional `info` |
| Sunrise | `sunrise/page.html` | Counterparty email review | Same reading-column blocks as detail; no sidebar |

List pages use the sidebar and a full-width `col-12` column. Detail and Sunrise pages use `col-12 col-lg-10 col-xl-8`. Auth pages use a centered `col-12 col-md-5 col-xl-4` form. Error pages use a two-column illustration layout on `main.container`.

`page-content` replaces the default header and `main`. Detail pages whose title arrives in an HTMX partial (transactions, accounts, counterparties, audit logs) use this block and must keep the header structure from section 6.1.

Primary list CTAs are `btn btn-primary`, often with `ms-2` and `lift`. Back actions on detail pages are icon-only `btn btn-white lift`.

### Sidebar

Authenticated shells include `components/sidebar.html` and `components/nav.html`. When those files change:

- Keep `.navbar-vertical.fixed-start.navbar-expand-md` so the content offset stays correct.
- This build’s navbar omits `navbar-light` / `navbar-dark`.
- Nested links: `ul.nav.nav-sm.flex-column`. Section labels: `h6.navbar-heading`.
- User photos are Gravatar images inside `.avatar.avatar-sm.avatar-online`.
- Search and notifications are left `offcanvas` drawers (`#sidebarOffcanvasSearch`, `#sidebarOffcanvasActivity`).

### Auth, error, and Sunrise

Auth pages load Dashkit and HTMX and skip authenticated `main.js`. Fill the `auth` block with a centered `h1.display-4`, muted subtitle, `.form-group` fields, and `btn btn-lg w-100 btn-primary`.

Error pages reuse the auth body classes (`bg-auth border-top border-top-2 border-primary`), omit application scripts, and fill the error blocks with an illustration, `h6.text-uppercase.text-muted`, `h1.display-4`, muted copy, and `btn btn-lg btn-primary`.

Sunrise pages keep the centered reading column, drop the sidebar, and use `text-secondary` / `text-body-secondary` for review copy. Protocol actions stay Dashkit buttons and cards.

## 5. HTMX patterns

List and detail data load as HTML partials from `/v1/...`. `main.js` sends `Accept: text/html` on authenticated HTMX requests. Default handling swaps 2xx and 422 and treats other 4xx/5xx as errors. Pages that need to render 4xx HTML override `htmxConfig`.

### Load a collection or record

```html
<section id="transactions" hx-get="/v1/transactions" hx-trigger="load, transactions-updated from:body, list-filter">
  <div class="card">
    <div class="card-body text-center">
      <div class="spinner-border" role="status">
        <span class="visually-hidden">Loading...</span>
      </div>
    </div>
  </div>
</section>
```

The swapped partial is a `.card` table, a detail card, or a `card-inactive` empty state. After settle, page JS calls `createList`, `createPageSizeSelect`, Choices, Flatpickr, and `new Tooltip(...)` as needed.

### Forms and mutations

- JSON bodies: `hx-ext="json-enc"`.
- Disable while requesting: `hx-disabled-elt`.
- Show a spinner: `hx-indicator="#loader"` with `span.htmx-indicator.spinner-border.spinner-border-sm`.
- Modal create/edit forms live in `modal-body`; the submit button sits in `modal-footer` and uses `form="..."`.
- Successful mutations usually respond with `HX-Trigger` events such as `transactions-updated`, `users-updated`, `accounts-updated`.

### Alerts

Toast-style page alerts use `#alerts.position-fixed.top-0.end-0.p-3.w-25`. Inline or modal alerts use a container (`#pageAlerts`, `#createUserAlerts`, `.alerts`) and the `Alerts` helper in `pkg/web/static/js/modules/alerts.js`.

```html
<div class="alert alert-danger alert-dismissible fade show" role="alert">
  <strong>Could not save.</strong> Check the form and try again.
  <button type="button" class="btn-close" data-bs-dismiss="alert" aria-label="Close"></button>
</div>
```

Variants: `alert-primary`, `alert-secondary`, `alert-success`, `alert-danger`, `alert-warning`, `alert-info`, `alert-light`, `alert-dark`. Confirmation copy inside modals uses `alert-light`. Operational failures use `alert-danger`. Protocol-disabled banners use `alert-warning` or `alert-danger` with `alert-heading`. Dashkit alerts in this app are solid contextual fills.

### Shared table partials

Reuse:

- `partials/components/table/search.html` — flush reverse search group
- `partials/components/table/pageSize.html` — Choices page-size select
- `partials/components/table/pagination.html` — List.js card footer pager

## 6. Component contracts

### 6.1 Page header and tabs

Shells emit this structure on list pages and on detail pages that fill `pretitle` / `pagetitle`. Pages that define `page-content` write it themselves:

```html
<div class="header">
  <div class="header-body">
    <div class="row align-items-center">
      <div class="col">
        <h6 class="header-pretitle">Members</h6>
        <h1 class="header-title">Dianna Smiley</h1>
      </div>
    </div>
    <ul class="nav nav-tabs nav-overflow header-tabs">
      <li class="nav-item">
        <a href="/transactions" class="nav-link active">
          Active Transfers <span class="badge rounded-pill text-bg-secondary-subtle">823</span>
        </a>
      </li>
    </ul>
  </div>
</div>
```

Keep `.header` / `.header-body` / `.header-pretitle` / `.header-title`. Header tabs are real links (`/accounts/{{ .ID }}/edit`) or Bootstrap tabs (transfer policy protocol filters). Optional subtitle: `p.header-subtitle`.

| Classes | When |
| --- | --- |
| `nav nav-tabs header-tabs` | Page-level sibling views and list filters |
| `nav nav-tabs nav-tabs-sm` | Compact tabs in the notifications offcanvas |
| `nav nav-sm flex-column` | Sidebar nested links |
| `nav-overflow` | Horizontal scroll for long tab rows |

### 6.2 Badges / status chips

| Look | Classes | When |
| --- | --- | --- |
| Solid | `badge bg-{color}` | Transfer status, archived, filter counts, nav version |
| Solid + text token | `badge text-bg-{color}` | High-contrast labels (policy action, address counts) |
| Subtle | `badge bg-{color}-subtle` | Low-emphasis labels, step numbers (`bg-primary-subtle text-primary`) |
| Subtle text pair | `badge text-bg-{color}-subtle` | Protocol chips, header tab counts |
| Pill | add `rounded-pill` | Counts on tabs and identity metadata |

`{color}` is `primary`, `secondary`, `success`, `info`, `warning`, `danger`, `light`, or `dark`.

Transfer status is rendered from `scene.Status`:

```html
<span class="badge bg-{{ .Status.Color }} {{ .Status.Opacity }}"
      title="{{ .Status.Tooltip }}"
      data-bs-toggle="tooltip">{{ .Status }}</span>
```

| Status | Color class | Extra |
| --- | --- | --- |
| Unspecified | `bg-secondary` | |
| Draft | `bg-light` | |
| Pending | `bg-info` | |
| Review | `bg-primary` | |
| Repair | `bg-warning` | |
| Accepted | `bg-success` | `bg-opacity-75` |
| Completed | `bg-success` | |
| Rejected | `bg-danger` | |

Keep status color and tooltip in the scene helper so tables and detail headers stay aligned.

### 6.3 Buttons

Always include `.btn` plus a variant. Sizes are `btn-sm`, default, `btn-lg`. Wrap icons in a normal `.btn`.

| Classes | When |
| --- | --- |
| `btn btn-primary` | Primary page action, create, save, send |
| `btn btn-secondary` | Cancel / close on modals and forms |
| `btn btn-success` | Accept / complete |
| `btn btn-danger` | Reject, delete, destructive confirm |
| `btn btn-warning` | Repair, archive |
| `btn btn-info` | Secondary send-preview action |
| `btn btn-dark` | Export, cancel-from-repair |
| `btn btn-white` | Filter, back, secondary actions on cards |
| `btn btn-light` | Compact protocol switcher on send |
| `btn btn-outline-*` | Copy-to-clipboard, compact sunrise actions |
| `btn btn-link` | Clear filters |
| `btn lift` | Hover lift on a primary or back CTA |
| `btn w-100` | Full-width auth submit |
| `btn-group` + `dropdown-toggle-split` | Send menu on the inbox |

Modal footer order is confirm (`btn-primary` / `btn-danger`) then dismiss (`btn-secondary`).

Policy and similar choice cards may use `btn btn-white` as a large selectable label paired with a visually hidden radio (`.btn-check` / `.policy-choice`). Selected state may use a small `appstyle` rule that reads `--bs-primary` and `--bs-primary-bg-subtle`.

### 6.4 Cards

`.card` already has border, radius, shadow, and bottom margin. `.card-header` is a flex row; put the title first so it grows. `h4.card-header-title` is the default for list filters and side panels. Detail cards may use `h3.card-title` or `h4.card-title.mb-0` when the header has no trailing actions.

```html
<div class="card">
  <div class="card-header">
    <h4 class="card-header-title">Contacts</h4>
    <button class="btn btn-sm btn-white">
      <i class="fe fe-plus-circle"></i> Add
    </button>
  </div>
  <div class="card-body">...</div>
</div>
```

| Class | When |
| --- | --- |
| `card-table` on `<table>` | Table flush with card edges |
| `card-inactive` | Empty collection |
| `card-fill` | Equal-height neighbor cards on detail pages |
| `card-pagination` + `pagination-tabs` | List.js pager in `card-footer` |

Empty collection:

```html
<div class="card card-inactive">
  <div class="card-body text-center">
    <div class="py-6">
      <img src="/static/img/illustrations/scale.svg" alt="..." class="img-fluid" style="max-width: 182px;" />
      <h1>No transfers yet!</h1>
      <p class="text-muted">Send a compliance travel rule message to get started!</p>
      <a href="/send" class="btn btn-primary mt-3">Start Travel Rule Transfer</a>
    </div>
  </div>
</div>
```

### 6.5 Detail records

Identity and compliance records use definition lists.

```html
<dl class="row">
  <dt class="col-4">Originator</dt>
  <dd class="col-8">
    Alice Example<br />
    <small class="text-secondary font-monospace">alice@example.com</small>
  </dd>
</dl>
```

Compact IVMS blocks use stacked `dt.text-secondary > small` labels. Neighbor cards on account and counterparty detail pages sit in `row` + `col-lg-4` / `col-lg-8` and use `card-fill`.

Flush metadata:

```html
<div class="list-group list-group-flush my-n3">
  <div class="list-group-item">
    <div class="row align-items-center">
      <div class="col"><h5 class="mb-0">Protocol</h5></div>
      <div class="col-auto">TRISA</div>
    </div>
  </div>
</div>
```

Current screens skip dashboard KPI cards, sparklines, and Chart.js. A later metric card should follow Dashkit’s row pattern (`h6.text-uppercase.text-muted`, `span.h2.mb-0`, optional `badge`) and then be documented here.

### 6.6 Avatars

```html
<div class="avatar avatar-xs align-middle me-2">
  <img class="avatar-img rounded-circle" src="{{ .Gravatar }}" alt="Avatar" />
</div>
<a class="item-name text-reset" href="#">Dianna Smiley</a>
```

| Class | Size / meaning |
| --- | --- |
| `avatar` | Profile header |
| `avatar-xs` | Table rows |
| `avatar-sm` | Sidebar user |
| `avatar-online` | Status pip on the sidebar user |

Keep the `.avatar > img.avatar-img.rounded-circle` structure.

### 6.7 Forms and plugins

Wrap fields in `.form-group`. Labels are `.form-label` (some older fields use a plain `label` with `mb-1`). Help text is `.form-text.text-body-secondary`. Two-column forms use `row` + `col-12 col-md-6` + `.form-group`.

```html
<div class="form-group">
  <label class="form-label" for="email">Email Address</label>
  <input type="email" class="form-control" id="email" name="email" required />
  <small class="form-text text-body-secondary">Used for login and notifications.</small>
</div>
```

| Class | When |
| --- | --- |
| `form-control` | Text, email, password, textarea, some selects |
| `form-select` | Native or Choices select |
| `form-select-sm` / `form-control-sm` | Compact filter and page-size controls |
| `form-control-flush` | Page-size select in a card header |
| `form-check` | Checkbox / radio |
| `form-check form-switch` | Enable toggles, repair request |

Merged icon field: `.input-group.input-group-merge` with `span.input-group-text` and a Feather icon. List search uses the shared `tableSearch` partial (`input-group-flush input-group-merge input-group-reverse`). Copy fields use a readonly `form-control` plus `btn btn-outline-secondary` and `data-clipboard-target`; `activateCopyButtons()` in `components.js` handles feedback.

| Need | Markup / helper |
| --- | --- |
| Date | `<input class="form-control" data-flatpickr />` then `createFlatpickr` after HTMX |
| Enhanced select | `<select class="form-select" data-choices>` then `createChoices` |
| Multi select filters | `<select multiple data-choices='{"searchEnabled": true}'>` |
| Country / network lists | `data-countries`, `data-networks`, and related helpers |
| Autosize | `data-autosize` on textarea |

After HTMX injects markup, call the helpers in `pkg/web/static/js/modules/components.js`. Choices in this app use the Dashkit classNames map (`dropdown-menu`, `dropdown-item`, `form-control`). Current screens use Flatpickr, Choices, autosize, List.js, and Bootstrap tooltips. Bundled Dropzone, Quill, input masks, and Chart.js stay unused until a screen needs them; if added, follow Dashkit data-attribute markup and document the pattern here.

### 6.8 Tables

Collection tables live inside cards and are powered by List.js. Keep tables inside cards. Collection pages use `table table-sm table-hover table-nowrap card-table`.

```html
<div class="card" id="userList" data-list='{"valueNames": ["item-name", "item-email"], "page": 25, "pagination": {"paginationClass": "list-pagination"}}'>
  <div class="card-header">
    <div class="row align-items-center">
      <div class="col"><!-- tableSearch --></div>
      <div class="col-auto me-n3"><!-- tablePageSize --></div>
      <div class="col-auto"><!-- filter dropdown --></div>
    </div>
  </div>
  <div class="table-responsive">
    <table class="table table-sm table-hover table-nowrap card-table">
      <thead>
        <tr>
          <th><a href="#" class="text-muted list-sort" data-sort="item-name">Name</a></th>
          <th></th>
        </tr>
      </thead>
      <tbody class="list fs-base">
        <tr>
          <td>
            <div class="avatar avatar-xs align-middle me-2">
              <img class="avatar-img rounded-circle" src="..." alt="" />
            </div>
            <a class="item-name text-reset" href="#">Dianna Smiley</a>
          </td>
          <td class="text-end"><!-- dropdown-ellipses --></td>
        </tr>
      </tbody>
    </table>
  </div>
  <!-- tablePagination -->
</div>
```

- Sort links: `text-muted list-sort` or `text-body-secondary list-sort` + `data-sort`.
- Body hook: `tbody.list.fs-base`. Searchable values need matching `item-*` classes.
- Hidden ISO timestamps (`span.d-none`) sit next to `<time>` so List.js can sort dates.
- Status uses `scene.Status` badges with tooltips.
- `data-list` JSON belongs on the same element that contains `.list` and `.list-search`.
- Default page size is 25, with 10 / 25 / 50 choices.
- List pages use the shared card pager partial. Standalone Bootstrap pagers stay unused.

Filter dropdown:

```html
<div class="dropdown">
  <button class="btn btn-sm btn-white" type="button" data-bs-toggle="dropdown" data-bs-auto-close="outside">
    <i class="fe fe-sliders me-1"></i> Filter <span class="badge bg-secondary ms-1">0</span>
  </button>
  <form class="dropdown-menu dropdown-menu-end dropdown-menu-card">
    <div class="card-header">
      <h4 class="card-header-title">Filters</h4>
      <button class="btn btn-sm btn-link text-reset" type="reset"><small>Clear filters</small></button>
    </div>
    <div class="card-body">...</div>
  </form>
</div>
```

### 6.9 Dropdowns, modals, lists

Row menus use `.dropdown-ellipses` + `fe-more-vertical`. Dropdown items usually include a Feather icon. `dropdown-toggle` carets are Feather icons via CSS.

```html
<div class="dropdown">
  <a href="#" class="dropdown-ellipses dropdown-toggle" role="button" data-bs-toggle="dropdown" aria-expanded="false">
    <i class="fe fe-more-vertical"></i>
  </a>
  <div class="dropdown-menu dropdown-menu-end">
    <a href="#!" class="dropdown-item"><i class="fe fe-eye"></i> View</a>
  </div>
</div>
```

Envoy modals use the stock Bootstrap `modal-header` / `modal-body` / `modal-footer` structure:

```html
<div id="createUserModal" class="modal" tabindex="-1">
  <div class="modal-dialog">
    <div class="modal-content">
      <div class="modal-header">
        <h4 class="modal-title">Add User</h4>
        <button type="button" class="btn-close" data-bs-dismiss="modal" aria-label="Close"></button>
      </div>
      <div class="modal-body">
        <div id="createUserAlerts" class="alerts"></div>
        <form id="createUserForm" hx-post="/v1/users" hx-ext="json-enc">...</form>
      </div>
      <div class="modal-footer">
        <span id="loader" class="htmx-indicator spinner-border spinner-border-sm" role="status" aria-hidden="true"></span>
        <button type="submit" form="createUserForm" class="btn btn-primary">Create</button>
        <button type="reset" form="createUserForm" class="btn btn-secondary" data-bs-dismiss="modal">Close</button>
      </div>
    </div>
  </div>
</div>
```

Open with `data-bs-toggle="modal" data-bs-target="#createUserModal"`. Wide previews use `modal-lg`. Some edit modals are empty shells that HTMX fills with `modal-dialog` markup. Place page-level modals in the `modals` block so they sit outside swapped sections.

Offcanvas drawers use `.offcanvas.offcanvas-start` with `.offcanvas-header` / `.offcanvas-body`. Notification lists use `list-group list-group-flush list-group-activity`. Flush lists in a card use `list-group list-group-flush`. Transfer policies render as `list-group-item` rows. The send-protocol chooser uses Bootstrap accordion (`accordion`, `accordion-item`, `accordion-button`, `accordion-body`).

### 6.10 Empty, loading, and error states

- Collection empty: `card card-inactive` + illustration + `h1` + muted copy + optional CTA.
- HTMX placeholder: card with centered `spinner-border` and visually hidden “Loading...”.
- In-button wait: `htmx-indicator spinner-border spinner-border-sm`.
- Full-page error: `errors/error.html`.

## 7. Anti-patterns

| Instead of | Use |
| --- | --- |
| `badge bg-success-soft` | `badge bg-success` for transfer status, or `badge bg-success-subtle` for a muted chip |
| `badge bg-success-subtle text-success` as a homemade recipe | `badge bg-success-subtle` or `badge text-bg-success-subtle` |
| `btn btn-light border` | `btn btn-white` |
| Custom page title row | `.header > .header-body > .header-pretitle + .header-title` |
| `img.rounded-circle` sized with width/height | `.avatar > img.avatar-img.rounded-circle` |
| Absolute icon inside an input | `.input-group.input-group-merge` |
| `nav-pills` for section tabs | `nav nav-tabs header-tabs` |
| Naked table on the page background | Card + `table table-sm table-nowrap card-table` |
| Three-dot `btn` in a table row | `a.dropdown-ellipses` + `fe-more-vertical` |
| Card-in-modal demo markup | `modal-header` / `modal-body` / `modal-footer` |
| Lucide / Bootstrap Icons / `data-feather` | `fe fe-*` |
| Hard-coded `#2C7BE5` on a button or badge | `btn-primary` / `bg-primary` / `bg-primary-subtle` |
| A second datepicker or select library | `data-flatpickr` / `data-choices` |

## 8. Extension rule

If a view needs a look beyond these contracts, add a shared theme class in CSS **and** document the class, allowed combinations, required markup, and anti-patterns in this file.

Page-level `appstyle` is reserved for local one-screen mechanics: tooltip width, `has-tooltip` cursor, selected policy-choice borders that read theme CSS variables, and similar helpers.

New visual variants belong in the shared theme. Keep OpenAPI / Scalar styling on the docs page.
