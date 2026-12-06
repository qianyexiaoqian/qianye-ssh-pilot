// 国家和地区的旗帜，用作服务器的头像。
// 图标来自 country-flag-icons（MIT 许可）里正方形的那一套，一共二百多面、不到 200 KB，随程序一起打包，不联网。
// Windows 自带的字体画不出旗帜 emoji（只会显示成两个字母），所以用图片。

const files = import.meta.glob("../../node_modules/country-flag-icons/1x1/*.svg", { eager: true, query: "?url", import: "default" }) as Record<string, string>;

/** 两位代码 → 图片地址。只收两位字母的代码；XA / XC / XO 这几个不是通用的地区代码，系统也叫不出名字，不列出来 */
const urls: Record<string, string> = {};
for (const [path, url] of Object.entries(files)) {
  const code = path.slice(path.lastIndexOf("/") + 1, -4);
  if (/^[A-Z]{2}$/.test(code) && !["XA", "XC", "XO"].includes(code)) urls[code] = url;
}

export interface Region {
  /** 两位代码，大写，例如 US */
  code: string;
  /** 中文名称（简称：香港、澳门、台湾） */
  name: string;
  /** 英文名称，搜索用 */
  en: string;
}

/** 系统给的中文名称太长的，用平常的叫法（有的系统版本即使要了简称，给的仍然是全称） */
const SHORT_NAMES: Record<string, string> = { HK: "香港", MO: "澳门" };

let all: Region[] | null = null;

/** 全部有旗帜的国家和地区，按中文名称的拼音排序 */
export function regions(): Region[] {
  if (all) return all;
  const zh = new Intl.DisplayNames(["zh-CN"], { type: "region", style: "short" });
  const en = new Intl.DisplayNames(["en"], { type: "region" });
  const name = (names: Intl.DisplayNames, code: string) => {
    try {
      return names.of(code) ?? code;
    } catch {
      return code;
    }
  };
  all = Object.keys(urls)
    .map((code) => ({ code, name: SHORT_NAMES[code] ?? name(zh, code), en: name(en, code) }))
    // 系统叫不出名字的（返回的还是代码本身）不列出来
    .filter((r) => r.name !== r.code)
    .sort((a, b) => a.name.localeCompare(b.name, "zh-CN"));
  return all;
}

/** 服务器放得最多的几个地方，排在选择面板的最前面 */
export const COMMON_REGIONS = ["US", "JP", "HK", "TW", "SG", "KR", "CN", "DE", "GB", "NL", "FR", "CA", "AU", "RU", "IN"];

export function flagURL(code: string): string | undefined {
  return urls[code];
}

export function regionName(code: string): string {
  return regions().find((r) => r.code === code)?.name ?? code;
}

/** 头像设置里的旗帜代码："flag:US" → "US"；不是旗帜、或者没有这面旗帜时返回 null（显示默认头像） */
export function flagOf(avatar: string | undefined | null): string | null {
  if (!avatar?.startsWith("flag:")) return null;
  const code = avatar.slice(5).toUpperCase();
  return urls[code] ? code : null;
}

export const avatarOfFlag = (code: string) => `flag:${code}`;

/** 按关键字查找国家或地区：中文名称、英文名称或两位代码。代码完全相同的排最前，其次是名称以关键字开头的 */
export function searchRegions(keyword: string): Region[] {
  const raw = keyword.trim();
  const kw = raw.toLowerCase();
  if (!kw) return regions();
  const rank = (r: Region) => (r.code.toLowerCase() === kw ? 0 : r.name.startsWith(raw) || r.en.toLowerCase().startsWith(kw) ? 1 : r.name.includes(raw) || r.en.toLowerCase().includes(kw) ? 2 : 3);
  return regions()
    .map((r) => ({ r, n: rank(r) }))
    .filter((x) => x.n < 3)
    .sort((a, b) => a.n - b.n)
    .map((x) => x.r);
}

/** 英文里常见、但和标准名称不一样的叫法 */
const ALIASES: Record<string, string> = { usa: "US", america: "US", uk: "GB", britain: "GB", england: "GB", korea: "KR", holland: "NL" };

/**
 * 从一段文字（服务器的名称、分组、标签）里猜它在哪个国家或地区，用来在选择面板里给出建议。
 * 认三种写法：中文名称（“日本”“香港”）、单独出现的大写两位代码（“US”“JP”）、单独出现的英文名称（“japan”“usa”）。
 */
export function guessRegions(text: string): string[] {
  const list = regions();
  const found: { code: string; at: number }[] = [];
  const add = (code: string, at: number) => {
    if (urls[code] && !found.some((f) => f.code === code)) found.push({ code, at });
  };
  for (const r of list) {
    const at = r.name.length >= 2 ? text.indexOf(r.name) : -1;
    if (at >= 0) add(r.code, at);
  }
  const byEn = new Map(list.filter((r) => !r.en.includes(" ")).map((r) => [r.en.toLowerCase(), r.code]));
  for (const m of text.matchAll(/[A-Za-z]+/g)) {
    const word = m[0];
    const lower = word.toLowerCase();
    // 两位代码只认大写的：小写的 “my”“in”“to”“no” 多半是普通单词
    if (word.length === 2 && word === word.toUpperCase() && list.some((r) => r.code === word)) add(word, m.index);
    else if (ALIASES[lower]) add(ALIASES[lower], m.index);
    else if (byEn.has(lower)) add(byEn.get(lower)!, m.index);
  }
  return found.sort((a, b) => a.at - b.at).map((f) => f.code);
}
