# Interface system

`src/app.css` owns semantic colors, typography, spacing, control geometry and focus. Components consume these tokens; screens arrange components.

| Purpose                                      | Component     |
| -------------------------------------------- | ------------- |
| Binary option with a visible label           | `SwitchRow`   |
| Binary option inside an already labelled row | `Switch`      |
| One choice among short alternatives          | `Segmented`   |
| Categorical selections and Events filters    | `ChoiceChips` |
| Explanatory guidance                         | `HelpPopover` |
| Form or editor                               | `Sheet`       |

Switches share one 38 × 22 px shape, including on, off, disabled, keyboard focus and reduced motion. `SwitchRow` owns label alignment, an optional description and a help slot. Do not recreate a binary option with a native checkbox or screen-specific switch CSS.

`ForgeBadge` is the one sign of a forge: beside a profile photo its mark sits in a notch cut out of the photo, on the window's own background. GitHub's Invertocat keeps [GitHub's logo rules](https://brand.github.com/foundations/logo): black or white, unaltered, off busy backgrounds. GitLab's [trademark guidelines](https://handbook.gitlab.com/handbook/marketing/brand-experience/trademark-guidelines/) allow its name but not its logo in another product's interface, so GitLab has a neutral merge sign.

Use `.button`, `.icon-button`, `.text-field` and `.group` for actions, fields and grouped surfaces; `.section-heading` titles a section of a scrolling screen, with its help and an `.end` action. Setting rows use the `--setting-*` spacing tokens; compact option rows use `--option-min-height`. Colors describe roles rather than screens; dark mode overrides their values.

The accent is the app's signature pink; no control uses the system accent. `--accent` (#ff4f8b light, #ff6b9d dark) colors marks without text: switches, focus ring, selection, tints, the compass needle. `--accent-fill` sits behind `--on-accent` white labels on filled buttons, menu highlights and chosen chips: #d12a68 light and #db2d6e dark reach 4.5:1 with white, and the dark one keeps 3:1 against the dark surface. `--accent-text` colors links, accent text and whatever waits for the person, such as Reply needed, Review requested or a notice: #b8255b light and #ff9abc dark reach 4.5:1 on every surface, the grey `--fill-strong` chip included. Red means failed, green passed or open. Orange marks only a running check and the CI and security icons in Events, where pink would read as the red of a failed check or as a release; never a link, a label or a notice.

Screens show a failure as a status word and its action, never as error text. The diagnostic goes to Problems, the toolbar bug: `--accent` while a problem is current or unseen, `--label-secondary` otherwise, absent when the list is empty. A failure that passes by itself, such as a dropped network, stays out of both until it has lasted 15 minutes.

Check changed controls with `wails3 task render` in both themes. Demo states cover Settings, disabled integration controls, rule editors and Events filters. Words shown to people belong in the locale catalog.
