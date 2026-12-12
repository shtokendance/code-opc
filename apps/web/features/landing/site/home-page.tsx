"use client";

import type { ComponentType, CSSProperties } from "react";
import Link from "@/features/landing/components/landing-link";
import { ArrowRight, ArrowUpRight } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { FAQSection } from "../components/faq-section";
import { anchorId } from "../components/changelog-page-client";
import {
  ActionLink,
  Container,
  actionClassName,
  Section,
  SectionHeader,
  focusRing,
} from "./primitives";
import { HERO_PROVIDERS } from "../components/provider-marks";
import { docsHrefForLocale, useLocale } from "../i18n";
import type { HomeDict } from "../i18n/types";
import { DownloadLink } from "../components/download/download-link";
import { OSIcon, OS_NAMES } from "../components/download/os-icons";
import { OtherDownloads } from "../components/download/other-downloads";
import { useDetectedPlatform } from "../components/download/use-detected-platform";
import { osOf, resolvePrimary } from "../utils/download-target";
import type { HomeDownload } from "../utils/home-download";
import { AutopilotsVisual, ChatVisual, RuntimesVisual, SkillsVisual, WorkflowVisual } from "./demo/feature-visuals";
import { HeroDemo } from "./demo/hero-demo";
import { CUSTOMER_LOGOS, type CustomerLogo } from "./customer-logos";
import { CtaBand, SitePage } from "./site-page";
import { SITE_PREVIEW } from "./sitemap";

export function HomePage({ download }: { download: HomeDownload }) {
  return (
    <SitePage>
      <Hero download={download} />
      <div className="site-rails">
        <Features />
        <Agents />
        <CtaBand />
      </div>
    </SitePage>
  );
}

/** The pill above the headline; it shows only while there is something to announce. */
const ANNOUNCEMENT: { label: string; href: string } | null = SITE_PREVIEW
  ? { label: "Announcement placeholder", href: "/blog" }
  : null;

function Hero({ download }: { download: HomeDownload }) {
  const { locale, t } = useLocale();
  const copy = t.home.hero;
  const docsHref = docsHrefForLocale(locale);
  const primary = resolvePrimary(useDetectedPlatform(download.platform), download.assets);
  const os = primary ? osOf(primary.key) : null;

  return (
    <section className="pt-site-hero pb-site-section">
      <Container className="max-w-site-wide">
        {ANNOUNCEMENT ? (
          <Link
            href={ANNOUNCEMENT.href}
            className={cn(
              "mb-5 inline-flex items-center gap-2 rounded-site-control border border-site-line bg-site-surface py-1 pr-3 pl-1 text-site-small text-site-ink-secondary transition-colors hover:border-site-line-strong",
              focusRing,
            )}
          >
            <span className="rounded-site-control bg-site-sunken px-2 py-0.5 text-site-ink">New</span>
            {ANNOUNCEMENT.label}
            <ArrowRight className="size-3.5 text-site-muted" aria-hidden />
          </Link>
        ) : null}
        <h1 className="font-site-display text-site-heading text-site-ink text-balance">{copy.headline}</h1>
        <p className="mt-3 max-w-[38rem] text-site-body text-site-muted text-pretty">{copy.lead}</p>
        <div className="mt-6 flex flex-wrap gap-2.5">
          {primary && os ? (
            <DownloadLink downloadKey={primary.key} href={primary.href} download className={actionClassName("primary", "lg")}>
              <OSIcon os={os} size={16} aria-hidden />
              {copy.downloadFor.replace("{os}", OS_NAMES[os])}
            </DownloadLink>
          ) : (
            <ActionLink href={docsHref} size="lg">
              {t.site.header.getStarted}
            </ActionLink>
          )}
        </div>
        {primary ? (
          <OtherDownloads primary={primary.key} assets={download.assets} sizes={download.sizes} version={download.version} />
        ) : null}
      </Container>
      <Container className="mt-10 max-w-site-wide lg:mt-12">
        <HeroDemo />
      </Container>
    </section>
  );
}

/** Logos share one visual area, so wide wordmarks and square seals read at the same weight. */
const LOGO_AREA = 2600;

function logoMaskStyle({ logo, ratio }: CustomerLogo): CSSProperties {
  const height = Math.min(40, Math.max(18, Math.sqrt(LOGO_AREA / ratio)));
  const mask = `url(/images/logos/${logo}.webp) center / 100% 100% no-repeat`;
  return {
    "--logo-h": `calc(${height.toFixed(1)}px * var(--logo-scale))`,
    aspectRatio: ratio,
    mask,
    WebkitMask: mask,
  } as CSSProperties;
}

function LogoWall() {
  const { t } = useLocale();
  return (
    <section aria-labelledby="logo-wall-title" className="pb-site-section">
      <Container className="max-w-site-wide">
        <h2 id="logo-wall-title" className="text-center text-site-small text-site-muted">
          {t.home.logoWall.title}
        </h2>
        <div className="group/wall mt-6 overflow-hidden mask-x-from-85% mask-x-to-100% motion-reduce:mask-none">
          <div className="flex w-max animate-site-marquee group-hover/wall:[animation-play-state:paused] motion-reduce:w-auto motion-reduce:animate-none">
            {[0, 1].map((copy) => (
              <ul
                key={copy}
                aria-hidden={copy === 1 || undefined}
                className={cn(
                  "flex shrink-0 items-center gap-x-8 pr-8 sm:gap-x-12 sm:pr-12 motion-reduce:w-full motion-reduce:flex-wrap motion-reduce:justify-center motion-reduce:gap-y-4 motion-reduce:pr-0 sm:motion-reduce:gap-y-6",
                  copy === 1 && "motion-reduce:hidden",
                )}
              >
                {CUSTOMER_LOGOS.map((logo) => (
                  <li key={logo.name} className="flex h-10 items-center">
                    <span
                      role="img"
                      aria-label={logo.name}
                      style={logoMaskStyle(logo)}
                      className="block h-(--logo-h) bg-site-muted transition-colors duration-200 [--logo-scale:0.8] hover:bg-site-ink sm:[--logo-scale:1]"
                    />
                  </li>
                ))}
              </ul>
            ))}
          </div>
        </div>
      </Container>
    </section>
  );
}

type FeatureId = keyof HomeDict["features"]["items"];

const FEATURES: { id: FeatureId; visual: ComponentType }[] = [
  { id: "runtimes", visual: RuntimesVisual },
  { id: "autopilots", visual: AutopilotsVisual },
  { id: "chat", visual: ChatVisual },
  { id: "workflows", visual: WorkflowVisual },
  { id: "skills", visual: SkillsVisual },
];

function Features() {
  const { t } = useLocale();
  return (
    <Section>
      <Container>
        <SectionHeader title={t.home.features.title} />
        <div className="mt-site-block grid gap-x-site-grid-col gap-y-site-grid-row md:grid-cols-2">
          {FEATURES.slice(0, 2).map((feature) => (
            <FeatureCard key={feature.id} {...feature} />
          ))}
        </div>
        <div className="mt-site-grid-row grid gap-x-site-grid-col gap-y-site-grid-row md:grid-cols-3">
          {FEATURES.slice(2).map((feature) => (
            <FeatureCard key={feature.id} {...feature} />
          ))}
        </div>
      </Container>
    </Section>
  );
}

const POPULAR_AGENTS = ["Antigravity", "Claude Code", "Codex", "Cursor", "GitHub Copilot", "OpenCode", "Hermes", "Qwen Code"];

function Agents() {
  const agents = POPULAR_AGENTS.map((name) => HERO_PROVIDERS.find((provider) => provider.name === name)!);
  const { locale, t } = useLocale();
  const copy = t.home.agents;
  const docsHref = docsHrefForLocale(locale);
  return (
    <Section>
      <Container>
        <h2 className="max-w-[44rem] font-site-display text-site-heading text-balance">
          <span className="block text-site-muted">{copy.lead}</span>
          <span className="block text-site-ink">{copy.title}</span>
        </h2>
        <ul className="mt-site-block grid grid-cols-2 gap-y-8 md:grid-cols-4 md:gap-y-10">
          {agents.map(({ name, Mark, size }, index) => (
            <li
              key={name}
              className={cn(
                "flex flex-col gap-8 border-site-line px-4 md:gap-10 md:px-5",
                index % 2 === 1 && "border-l",
                index % 4 !== 0 && "md:border-l",
                index % 4 === 2 && "max-md:border-l-0",
              )}
            >
              <span className="flex size-7 items-center text-site-muted">
                <Mark className={size ?? "size-6"} />
              </span>
              <span className="text-site-body text-site-muted">{name}</span>
            </li>
          ))}
        </ul>
        <ActionLink href={`${docsHref}/providers`} tone="ghost" className="mt-8 ml-1 md:mt-10 md:ml-2">
          {copy.all}
          <ArrowUpRight className="size-4" aria-hidden />
        </ActionLink>
      </Container>
    </Section>
  );
}

function FeatureCard({ id, visual: Visual }: (typeof FEATURES)[number]) {
  const { title, body, alt } = useLocale().t.home.features.items[id];
  return (
    <div>
      <div role="img" aria-label={alt} data-frost={id} className="site-frost aspect-[4/3] rounded-site-panel">
        <Visual />
      </div>
      <h3 className="mt-4 text-site-card text-site-ink">{title}</h3>
      <p className="mt-site-stack max-w-[32rem] text-site-body text-site-muted">{body}</p>
    </div>
  );
}
