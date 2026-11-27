# `rawgo-colors` Architecture

## 1. Module Independence and Boundaries

`github.com/ericsonweah/rawgo/primitives/colors` is a 100% standalone Go module using only the Go 1.27 standard library:
- **Zero third-party or sibling dependencies**: Does not import `golang.org/x/term`, `golang.org/x/sys`, CGo, or any other RawGo primitive (`console`, `logger`, `highlight`).
- **Reverse independence**: `primitives/console`, `primitives/logger`, and `primitives/highlight` do not import `primitives/colors`. Cross-primitive composition lives in `mvc/colors_mvc.go` and consuming applications.
- **Zero import side effects**: Package initialization runs no `init()` functions, spawns no goroutines, performs no `os.Getenv` calls, and neither inspects nor mutates terminal state.

## 2. SGR State Machine and Nested Restoration (`style.go`)

Rather than concatenating opaque strings with trailing `\x1b[0m` resets that break outer styles, `rawgo-colors` models styled composition as a tree of immutable `Span` values evaluated by `sgrRenderState`:

1. At each `Span`, `resolveChildStyle(parent, style, profile)` computes the effective `resolvedStyle` (`fg`, `bg`, `attrs`), automatically downgrading colors to `profile.ColorDepth()` and filtering attributes through `profile.AllowAttributes()`.
2. `transitionSGR(dst, from, to)` emits the minimal ECMA-48 SGR diff between the currently active line state (`activeOnLine`) and the target state:
   - If `to.isEmpty()`, it emits `\x1b[0m`.
   - If `AttrBold` or `AttrDim` is removed (`(from.attrs &^ to.attrs) & (AttrBold | AttrDim) != 0`), it emits `22` (normal intensity) and immediately re-asserts `1` (`AttrBold`) or `2` (`AttrDim`) if the remaining target state still requires it.
   - Individual attribute removals emit `23` (no italic), `24` (no underline), `27` (no inverse), and `29` (no strikethrough).
   - Color changes emit `39`/`49` (`ColorDefault` or return to uncolored), `30..37`/`40..47` (standard 8), `90..97`/`100..107` (bright 8), `38;5;n`/`48;5;n` (256-color), or `38;2;r;g;b`/`48;2;r;g;b` (24-bit RGB).

## 3. Single-Pass Bounded Streaming Sanitizer (`sanitize.go`)

`streamSanitizerCore` processes untrusted bytes in $O(N)$ time and $O(1)$ space (`[4]byte` UTF-8 rune assembly buffer + state enum + sequence byte counter):
- **UTF-8 continuation safety**: Multi-byte UTF-8 sequences are validated before rune dispatch. If a truncated multi-byte prefix (e.g., `0xC2`) is interrupted by a non-continuation byte such as `0x1B` (`ESC`), the invalid prefix is immediately flushed as `U+FFFD` and `0x1B` is processed as an `ESC` initiator, preventing attackers from hiding terminal escapes after malformed UTF-8 lead bytes.
- **Bounded control strings**: Unterminated CSI sequences abort after `maxCSIParamBytes` (`256` bytes) and unterminated OSC/DCS/APC/PM/SOS control strings abort after `maxControlStringBytes` (`4096` bytes) or `\n`, preventing memory exhaustion or stream swallowing.
