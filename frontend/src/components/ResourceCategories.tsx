import type { ReactNode } from "react";
import { useControlId } from "../ui/identifiers";
import { Icon } from "../kube-design/primitives";

type Category = { id: string; name: string; count?: number; status?: string };
export default function ResourceCategories({
  label,
  icon,
  items,
  value,
  onChange,
  actions,
  itemProps,
}: {
  label: string;
  icon: string;
  items: Category[];
  value: string;
  onChange: (id: string) => void;
  actions?: ReactNode;
  itemProps?: (item: Category) => Record<string, any>;
}) {
  const id = useControlId("categories");
  return (
    <div className="resource-categories">
      <span className="resource-categories-label" id={id}>
        <Icon name={icon} />
        {label}
      </span>
      <div
        className="resource-category-list"
        role="tablist"
        aria-labelledby={id}
        onKeyDown={(event) => {
          if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key))
            return;
          const tabs = Array.from(
            event.currentTarget.querySelectorAll<HTMLButtonElement>(
              '[role="tab"]',
            ),
          );
          const index = tabs.indexOf(event.target as HTMLButtonElement);
          if (index < 0) return;
          event.preventDefault();
          const next =
            event.key === "Home"
              ? 0
              : event.key === "End"
                ? tabs.length - 1
                : (index + (event.key === "ArrowLeft" ? -1 : 1) + tabs.length) %
                  tabs.length;
          tabs[next]?.focus();
          tabs[next]?.click();
        }}
      >
        {items.map((item) => (
          <button
            {...itemProps?.(item)}
            key={item.id}
            type="button"
            role="tab"
            aria-selected={value === item.id}
            tabIndex={value === item.id ? 0 : -1}
            onClick={() => onChange(item.id)}
          >
            {item.status && (
              <span
                className="resource-category-status"
                data-status={item.status}
              />
            )}
            <span className="resource-category-name">{item.name}</span>
            {item.count !== undefined && (
              <span className="resource-category-count">{item.count}</span>
            )}
          </button>
        ))}
      </div>
      {actions && <div className="resource-category-actions">{actions}</div>}
    </div>
  );
}
