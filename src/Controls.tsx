import { MonitorSmartphone, Moon, Sun } from "lucide-preact";
import { cycleTheme, linked, setLinked, theme } from "./state.ts";

export function ThemeButton() {
  const Icon = theme.value === "dark" ? Moon : Sun;
  return (
    <button type="button" class="icon" aria-label="Theme" onClick={cycleTheme}>
      <Icon />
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
      aria-pressed={linked.value}
      onClick={() => setLinked(!linked.value)}
    >
      <MonitorSmartphone />
    </button>
  );
}
