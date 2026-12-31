import { Level, Menu } from "@kubed/design-components";
import { AiDuotone } from "./icons";
import { useLayoutEffect, useRef, useState } from "react";
import { Tooltip } from "./Tooltip";
import {
  Button,
  Icon,
  Link,
  Spinner,
  Textarea,
  eventDetail,
  follow,
} from "./primitives";

export function TopNavigation(p: any) {
  return (
    <Level as="header" className="dk-top-navigation">
      {p.children}
    </Level>
  );
}
export function AssistantMark() {
  return (
    <span className="assistant-mark" aria-hidden="true">
      <AiDuotone size={24} />
    </span>
  );
}
export function BreadcrumbGroup(p: any) {
  const items: any[] = p.items || [];
  return (
    <nav aria-label={p.ariaLabel} className="dk-breadcrumbs">
      <ol>
        {items.map((item, index) => (
          <li key={index}>
            {index > 0 && <Icon name="chevron-right" />}
            {index === items.length - 1 ? (
              <span aria-current="page">{item.text}</span>
            ) : (
              <Link href={item.href} onFollow={p.onFollow}>
                {item.text}
              </Link>
            )}
          </li>
        ))}
      </ol>
    </nav>
  );
}
type NavigationLink = { href: string; text: string; iconName?: string };
export function SideNavigation({
  items,
  activeHref,
  onFollow,
}: {
  items: NavigationLink[];
  activeHref: string;
  onFollow: (event: any) => void;
}) {
  return (
    <Menu className="dk-nav" selectedKey={activeHref}>
      {items.map(({ href, text, iconName }) => (
        <Menu.MenuItem key={href}>
          <a
            href={href}
            aria-current={href === activeHref ? "page" : undefined}
            className="dk-nav-link"
            onClick={(e) => follow(e, href, onFollow)}
          >
            {iconName && <Icon name={iconName} />}
            {text}
          </a>
        </Menu.MenuItem>
      ))}
    </Menu>
  );
}
export function PromptInput(p: any) {
  const composing = useRef(false);
  const composer = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const input = composer.current?.querySelector("textarea");
    if (input && !composing.current && input.value !== p.value) {
      input.value = p.value;
    }
  }, [p.value]);
  return (
    <div className="dk-composer" ref={composer}>
      <Textarea
        {...p}
        disabled={false}
        rows={p.minRows || 2}
        nativeInputAttributes={{
          // Give the input method ownership of the draft until it commits.
          value: undefined,
          defaultValue: p.value,
          "aria-describedby": p.ariaDescribedBy,
          onCompositionStart: () => (composing.current = true),
          onCompositionEnd: (
            event: React.CompositionEvent<HTMLTextAreaElement>,
          ) => {
            composing.current = false;
            p.onChange?.(eventDetail({ value: event.currentTarget.value }));
          },
        }}
        onChange={(event: any) => {
          if (!composing.current) p.onChange?.(event);
        }}
        onKeyDown={({ detail: e }: any) => {
          if (
            e.key !== "Enter" ||
            e.shiftKey ||
            composing.current ||
            e.nativeEvent?.isComposing ||
            e.keyCode === 229
          )
            return;
          e.preventDefault();
          if (!p.disabled && !p.disableActionButton) p.onAction?.();
        }}
      />
      <div className="dk-composer-actions">
        <div className="dk-composer-secondary">{p.secondaryActions}</div>
        {p.customPrimaryAction || (
          <Button
            variant={p.actionButtonText ? "primary" : "icon"}
            ariaLabel={p.i18nStrings?.actionButtonAriaLabel || "发送"}
            iconName={p.actionButtonIconName || "send"}
            disabled={p.disabled || p.disableActionButton}
            onClick={p.onAction}
          >
            {p.actionButtonText}
          </Button>
        )}
      </div>
    </div>
  );
}
export function Wizard(p: any) {
  const active = p.activeStepIndex || 0;
  const busy = p.isLoadingNextStep;
  const strings = p.i18nStrings || {};
  const steps = p.steps || [];
  const move = (requestedStepIndex: number) =>
    p.onNavigate?.(eventDetail({ requestedStepIndex }));
  return (
    <div className="dk-wizard">
      <ol aria-label={strings.navigationAriaLabel} className="dk-wizard-steps">
        {steps.map((step: any, index: number) => (
          <li key={index} aria-current={index === active ? "step" : undefined}>
            <span className="dk-step-number">
              {index < active ? <Icon name="check" /> : index + 1}
            </span>
            {step.title}
          </li>
        ))}
      </ol>
      {steps[active]?.content}
      <div className="ui-dialog__footer">
        <Button disabled={busy} onClick={p.onCancel}>
          {strings.cancelButton}
        </Button>
        {active > 0 && (
          <Button disabled={busy} onClick={() => move(active - 1)}>
            {strings.previousButton}
          </Button>
        )}
        <Button
          variant="primary"
          loading={busy}
          onClick={() =>
            active === steps.length - 1 ? p.onSubmit?.() : move(active + 1)
          }
        >
          {active === steps.length - 1
            ? p.submitButtonText
            : strings.nextButton}
        </Button>
      </div>
    </div>
  );
}
export function LineChart(p: any) {
  const figure = useRef<HTMLElement>(null);
  const [width, setWidth] = useState(760);
  useLayoutEffect(() => {
    const element = figure.current;
    if (!element) return;
    const resize = new ResizeObserver(([entry]) => {
      setWidth(Math.max(180, Math.round(entry.contentRect.width)));
    });
    resize.observe(element);
    return () => resize.disconnect();
  }, [p.statusType]);
  if (p.statusType === "loading") return <Spinner ariaLabel="正在加载统计" />;
  const [start, end] = (p.xDomain || []).map(Number);
  const [min, max] = p.yDomain || [0, 1];
  if (!Number.isFinite(start) || !Number.isFinite(end))
    return <div className="kube-empty">{p.empty}</div>;
  const height = p.height || 260;
  const left = 28,
    right = width - 22,
    top = 24,
    bottom = height - 34;
  const x = (value: number) =>
    left + ((value - start) / (end - start || 1)) * (right - left);
  const y = (value: number) =>
    bottom - ((value - min) / (max - min || 1)) * (bottom - top);
  const palette = ["#25835c", "#bd3551", "#337fbd"];
  const tickCount = width < 380 ? 4 : 5;
  const dates = Array.from(
    { length: tickCount },
    (_, index) => start + ((end - start) * index) / (tickCount - 1),
  );
  return (
    <figure ref={figure} className="dk-chart">
      <svg
        role="img"
        aria-label={p.ariaLabel}
        viewBox={`0 0 ${width} ${height}`}
        height={height}
      >
        <text x={left} y={14}>
          {p.yTitle}
        </text>
        {[min, Math.round((min + max) / 2), max]
          .filter((v, i, all) => all.indexOf(v) === i)
          .map((value) => (
            <g key={value}>
              <line x1={left} x2={right} y1={y(value)} y2={y(value)} />
              <text x={left - 8} y={y(value) + 4} textAnchor="end">
                {p.yTickFormatter?.(value) ?? value}
              </text>
            </g>
          ))}
        {dates.map((value, i) => (
          <text key={i} x={x(value)} y={height - 12} textAnchor="middle">
            {p.xTickFormatter?.(new Date(value))}
          </text>
        ))}
        {(p.series || []).map((series: any, index: number) => (
          <g key={index} stroke={palette[index % palette.length]}>
            <polyline
              points={series.data
                .map((point: any) => x(Number(point.x)) + "," + y(point.y))
                .join(" ")}
              fill="none"
              strokeWidth={2}
              vectorEffect="non-scaling-stroke"
            />
            {series.data.map((point: any, i: number) => (
              <Tooltip
                key={i}
                content={[series.title, p.xTickFormatter?.(point.x), point.y]
                  .filter((value) => value != null)
                  .join(" · ")}
                renderTrigger={(triggerProps) => (
                  <circle
                    {...triggerProps}
                    cx={x(Number(point.x))}
                    cy={y(point.y)}
                    r={3}
                    fill={palette[index % palette.length]}
                    tabIndex={0}
                  />
                )}
              />
            ))}
          </g>
        ))}
      </svg>
      {!p.hideLegend && (
        <figcaption className="dk-chart-legend">
          {(p.series || []).map((series: any, index: number) => (
            <span key={index}>
              <i style={{ background: palette[index % palette.length] }} />
              {series.title}
            </span>
          ))}
        </figcaption>
      )}
    </figure>
  );
}
