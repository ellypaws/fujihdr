import { MonitorSmartphone, Moon, Sun } from "lucide-preact";
import { cycleTheme, linked, setLinked, theme } from "./state.ts";

export function ThemeButton() {
  const label = theme.value === "dark" ? "Use light theme" : "Use dark theme";
  return (
    <button type="button" class="icon" aria-label={label} title={label} onClick={cycleTheme}>
      {theme.value === "dark" ? <Sun /> : <Moon />}
    </button>
  );
}

/** Off, this device browses on its own. On, it moves with the other linked devices. */
export function LinkButton() {
  return (
    <button
      type="button"
      class="icon latch"
      aria-label="Same view on every device"
      title={linked.value ? "Browse independently" : "Follow the shared view"}
      aria-pressed={linked.value}
      onClick={() => setLinked(!linked.value)}
    >
      <MonitorSmartphone />
    </button>
  );
}
