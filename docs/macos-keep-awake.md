# macOS keep-awake

PromptHelm can prevent idle system sleep while it has an active workload on
macOS. The feature is opt-in and disabled by default.

## Mechanism

PromptHelm owns one short-lived child process:

```text
caffeinate -i -w <prompthelm-pid>
```

`caffeinate -i` creates Apple's `kIOPMAssertionTypePreventUserIdleSystemSleep`
power assertion (`PreventUserIdleSystemSleep`). It requires no administrator
privileges and is released automatically when `caffeinate` exits. `-w` makes
`caffeinate` exit when the PromptHelm process exits, including unexpected
termination, so no helper process or persistent power setting is left behind.
PromptHelm also stops and reaps the child on normal release and shutdown.

`-i` prevents **idle system sleep** only. The display may still dim and sleep,
and normal screen locking and authentication continue to work. macOS may still
sleep for lid close, the Apple menu, low battery, thermal protection, or other
reasons; an idle-sleep assertion is not an unconditional lid-close override.

## Closed-lid operation

Apple documents closed-display ("clamshell") mode for Mac notebooks when the
Mac is connected to power, an external display is connected, and an external
keyboard and mouse or trackpad are available. In that supported configuration
the Mac can keep running with the lid closed while PromptHelm's assertion
prevents idle system sleep.

Requirements and limitations:

- A Mac notebook in a configuration macOS supports for closed-display mode.
- Connected to a power adapter (or a display that supplies power).
- An external display connected and awake.
- An external keyboard and mouse or trackpad.
- Lid-close sleep is still a macOS decision. If external power or the external
  display is disconnected, or the hardware configuration is unsupported,
  macOS may sleep despite the assertion. Forced sleep, shutdown, battery
  exhaustion, and thermal protection are never prevented.

On a desktop Mac there is no lid; only idle sleep prevention applies. On
non-macOS platforms keep-awake reports unavailable and leaves behavior
unchanged.

## Battery, heat, and ventilation

Keeping a Mac awake uses more battery power and can generate more heat than
normal sleep. Use it on power when possible, keep vents unobstructed, and do
not run a closed laptop inside a bag, drawer, or other enclosed space. PromptHelm
releases the assertion as soon as no eligible workload is active or the
preference is disabled.

## Menu bar icon feasibility

The menu bar icon is omitted because PromptHelm is a pure-Go Bubble Tea
terminal application distributed as a standalone cross-compiled CLI
(`CGO_ENABLED=0` in release builds), with no `.app` bundle, `Info.plist`,
`NSApplication` run loop, or signing/entitlement setup. A native
`NSStatusItem` needs AppKit (cgo/Objective-C or a separate helper process) and
would change packaging, cross-compilation, and application termination/window
lifecycle behavior. That is a disproportionate architectural and compatibility
risk for an optional indicator, so the existing terminal status display and
settings row remain the source of truth.
