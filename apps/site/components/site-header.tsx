"use client";
import { BrandMark } from "@reignhub/account-ui";
import { useT, useLocale } from "./locale";
import { LocalizedLink as Link } from "./locale";
import { localizeHref, switchLocale } from "../lib/i18n";

import { usePathname } from "next/navigation";
import { ThemeButton } from "./site-theme";
import { Menu } from "lucide-react";

export function SiteHeader() {
  const t = useT();
  const locale = useLocale();
  const pathname = usePathname();
  const links = [
    ["/docs", t("文档")],
    ["https://github.com/monkeyWie/reignhub", "GitHub"],
    ["/web", t("网页版")],
  ];
  return (
    <header className="site-header">
      <div className="site-header-inner">
        <Link href="/" className="brand" aria-label={t("ReignHub 首页")}>
          <BrandMark size={28} /> ReignHub
        </Link>
        <nav className="site-nav" aria-label={t("主导航")}>
          {links.map(([href, title]) => (
            <Link
              key={href}
              href={href}
              aria-current={
                pathname === localizeHref(href, locale) ? "page" : undefined
              }
            >
              {title}
            </Link>
          ))}
        </nav>
        <div className="site-header-actions">
          <a
            className="site-language-link"
            onClick={(event) => {
              const next = locale === "en" ? "zh-CN" : "en";
              const url = new URL(location.href);
              url.pathname = switchLocale(url.pathname, next);
              url.searchParams.set("lang", next);
              event.currentTarget.href = url.href;
            }}
            href={
              switchLocale(pathname, locale === "en" ? "zh-CN" : "en") +
              "?lang=" +
              (locale === "en" ? "zh-CN" : "en")
            }
            hrefLang={locale === "en" ? "zh-CN" : "en"}
            lang={locale === "en" ? "zh-CN" : "en"}
            aria-label={
              locale === "en"
                ? "Switch to Simplified Chinese"
                : "Switch to English"
            }
          >
            {locale === "en" ? "简体中文" : "English"}
          </a>
          <ThemeButton />
        </div>
        <details className="site-mobile-menu" key={pathname}>
          <summary aria-label={t("展开导航")}>
            <Menu size={22} />
          </summary>
          <nav aria-label={t("移动导航")}>
            {links.map(([href, title]) => (
              <Link
                key={href}
                href={href}
                aria-current={
                  pathname === localizeHref(href, locale) ? "page" : undefined
                }
              >
                {title}
              </Link>
            ))}
          </nav>
        </details>
      </div>
    </header>
  );
}
