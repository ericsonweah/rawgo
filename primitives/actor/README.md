# `github.com/ericsonweah/rawgo/primitives/actor`

Zero-dependency Erlang/Akka-style actor system, priority/bounded mailboxes, `OneForOne` & `AllForOne` supervision trees, dead-letter office, virtual grain activation, and location-transparent remote messaging for Go.

## Capabilities

- **Location-Transparent `PID` & Priority Mailboxes (`System`, `PID`, `Props`)**:
  - High-priority control/system lane (`SendPriority`) and bounded user mailbox with dead-letter routing (`DeadLetters`).
- **`OneForOne` & `AllForOne` Supervision Trees (`SupervisorStrategy`, `SupervisorDirective`)**:
  - Automatic panic recovery with `DirectiveResume`, `DirectiveRestart`, `DirectiveStop`, and `DirectiveEscalate`.
- **`Ask` Request/Reply Futures & Virtual Grains (`Ask`, `RegisterGrainKind`, `AskGrain`)**:
  - Context/timeout-bounded `Ask` futures and on-demand virtual actor (`kind/identity`) activation.
- **Location-Transparent Remote Actor Mesh (`RemoteTransport`, `DeliverRemote`)**:
  - Pluggable remote envelope transport for cross-node actor messaging over encrypted mesh tunnels.
