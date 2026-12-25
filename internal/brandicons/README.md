# Shared brand icons

`paths.json` contains monochrome SVG paths on a 24 × 24 viewBox, embedded locally
by the NSGo client and available to the website. Preserve the upstream paths and
render with semantic foreground colors; never fetch artwork during navigation.
Brand names and logos remain the property of their respective owners.

The ReignHub mark uses the project's monochrome cat and R silhouette, with
the inner contour reversed for nonzero fills.

## Platform and sign-in marks

[Simple Icons 11.15.0](https://github.com/simple-icons/simple-icons/tree/11.15.0/icons)
provides the platform, browser, GitHub and Google paths under
[CC0 1.0](https://github.com/simple-icons/simple-icons/blob/16.38.0/LICENSE.md).
Upstream slugs include `windows11`, `googlechrome`, `microsoftedge` and `firefoxbrowser`.

## Agent artwork

Each file in [agents](agents) is named after the exact built-in Provider ID.
The shared controller loads these SVGs once, preserving fixed fills and gradients.
Use `currentColor` for monochrome artwork so it remains legible in both themes.

- [LobeHub icons-static-svg 1.107.0](https://www.npmjs.com/package/@lobehub/icons-static-svg/v/1.107.0)
  supplies the color variants of `claudecode`, `deepseek`, `gemini`,
  `kiro` and `muse`, and the single-color `grok` and `openai` paths. Codex uses the
  ChatGPT knot (`openai`) in the theme foreground. The Antigravity mark
  uses LobeHub's outline and palette with SVG gradients in place of the
  masks and blur filters unsupported by NSGo's native renderer.
  See the [MIT license](LICENSE-LobeHub.txt).
- Cursor and Pi use [Simple Icons 16.38.0](https://github.com/simple-icons/simple-icons/tree/16.38.0/icons)
  under CC0. The Pi source is [pi.dev](https://pi.dev/favicon.svg).
- [OpenCode](https://opencode.ai/brand/files/opencode-logo-transparent-light.svg)
  uses the transparent two-tone variant centered in a square viewBox.

The `zcode` path is the ZCode product mark from the header of the
[official ZCode documentation](https://zcode.z.ai/en/docs/install).
Its three contours are scaled together from the original 256 × 218 viewBox
and centered in the shared square.

The controller lookup lives in
[`brand_icons.go`](../../clients/nsgo/hubui/brand_icons.go), shared by the home
overview, Agent settings, session rows, Agent tree nodes and conversation identity.
Select logos by exact Provider ID, never by arbitrary display-name substrings or
by the selected model. Each built-in Provider has a brand mark. Unrecognized
Providers use Lucide Bot.
