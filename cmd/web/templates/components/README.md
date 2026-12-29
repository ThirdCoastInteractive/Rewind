# Shared UI components

`ButtonWithOptions`, `FormButtonWithOptions`, and `LinkButtonWithOptions` share one button renderer. Pass `ButtonOptions` for the visual variant, size, pending signal, pending label, and disabled state. A pending action button gets `data-indicator:<kebab-case-signal>`; put the same `PendingSignal` on `DataStarForm` when the form owns the request. This keeps disabled and busy state attached to the request that can actually finish.

`FieldInput`, `FieldTextarea`, `FieldSelect`, `OptionSelect`, `CheckboxField`, and `FontSelect` use `FieldOptions` for label, stable ID, help or error text, required state, and saved value. They connect descriptions with `aria-describedby`; textarea values render as text content. `OptionSelect` keeps unknown saved enum values visible, and `FontSelect` adapts installed font names to the same option renderer.

`Panel`, `Disclosure`, `StatusBadge`, `FileAvailability`, `Progress`, `DialogShell`, `Toolbar`, `TabList`/`TabButton`, and `TreeRow` cover common grouping and status patterns. `FileAvailability` reports whether a generated export file is available independently of its publish status. `DialogShell` is a native `<dialog>`; open it with `showModal()` and close it with `close()` so the browser supplies modal focus behavior.

## Migrated callers

The initial shared-component migration covers exports queue controls and status, jobs actions, network controls, creator desk, show workspace and section tabs, settings, YouTube administration, video detail/show actions, and clip inspector fields. `CutButton` and `CutIconButton` remain compatibility adapters into the shared button renderer.

Specialized transport controls, destructive actions with confirmation semantics, and editor canvas/timeline interactions remain local where their behavior is domain-specific. Migrate those when their interaction contract can be preserved directly; avoid replacing them with a generic control that changes keyboard, confirmation, or request behavior.
