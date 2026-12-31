import { Icon } from "./primitives";
import aiIcon from "@kubed/icons/dist/aiDuotone.js";
import gearIcon from "@kubed/icons/dist/gear2Duotone.js";
import humanIcon from "@kubed/icons/dist/humanDuotone.js";
import topologyIcon from "@kubed/icons/dist/topologyDuotone.js";
import logIcon from "@kubed/icons/dist/log.js";

// The per-icon CommonJS entry points expose their component as exports.default.
function iconComponent<T>(entry: T): T {
  return (entry as T & { default?: T }).default ?? entry;
}
export const AiDuotone = iconComponent(aiIcon);
export const Gear2Duotone = iconComponent(gearIcon);
export const HumanDuotone = iconComponent(humanIcon);
export const TopologyDuotone = iconComponent(topologyIcon);
export const Log = iconComponent(logIcon);

function icon(name: string) {
  const Component = (p: any) => (
    <span className={p.className} style={p.style}>
      <Icon name={name} />
    </span>
  );
  return Object.assign(Component, { designIconName: name });
}
export const ChevronLeft = icon("angle-left");
export const Cpu = icon("script");
export const LayoutDashboard = icon("grid-view");
export const LayoutGrid = icon("grid-view");
export const List = icon("list-view");
export const Network = icon("share");
export const Plus = icon("add-plus");
export const Search = icon("search");
export const Settings = icon("settings");
export const User = icon("user-profile");
export const X = icon("close");
