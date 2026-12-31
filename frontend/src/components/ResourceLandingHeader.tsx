import React from "react";
import { C } from "../kube-design/controls";
import { navigate } from "../console";

type Tab = { id: string; label: string; route: string };
export default function ResourceLandingHeader({
  view,
  tabs,
  title,
  description,
  iconName,
  label,
  children,
}: {
  view: string;
  tabs: Tab[];
  title: string;
  description: string;
  iconName: string;
  label: string;
  children?: React.ReactNode;
}) {
  return (
    <div className="gateway-landing-header">
      <C.Container
        header={
          <C.Header
            variant="h1"
            iconName={iconName}
            iconSize={40}
            description={description}
          >
            {title}
          </C.Header>
        }
      >
        <div className="gateway-landing-toolbar">
          <nav
            className="gateway-landing-tabs"
            aria-label={label}
            onKeyDown={(event) => {
              if (
                !["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)
              )
                return;
              const tabs = Array.from(
                event.currentTarget.querySelectorAll<HTMLAnchorElement>(
                  '[role="tab"]',
                ),
              );
              const index = tabs.indexOf(
                document.activeElement as HTMLAnchorElement,
              );
              if (index < 0) return;
              event.preventDefault();
              const next =
                event.key === "Home"
                  ? 0
                  : event.key === "End"
                    ? tabs.length - 1
                    : (index +
                        (event.key === "ArrowLeft" ? -1 : 1) +
                        tabs.length) %
                      tabs.length;
              tabs[next]?.focus();
              tabs[next]?.click();
            }}
          >
            <C.Tabs
              type="button"
              activeTabId={view}
              onChange={({ detail }: any) =>
                navigate(
                  tabs.find((tab) => tab.id === detail.activeTabId)?.route ||
                    tabs[0].route,
                )
              }
              tabs={tabs.map((section) => ({
                id: section.id,
                label: (
                  <a
                    href={"#" + section.route}
                    role="tab"
                    aria-selected={section.id === view}
                    tabIndex={section.id === view ? 0 : -1}
                    onClick={(event) => {
                      event.preventDefault();
                      navigate(section.route);
                    }}
                  >
                    {section.label}
                  </a>
                ),
              }))}
            />
          </nav>
          {children}
        </div>
      </C.Container>
    </div>
  );
}
