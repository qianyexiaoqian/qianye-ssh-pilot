import { useMemo, useState } from "react";
import { Check, Search } from "lucide-react";
import { cn } from "../lib/format";
import { COMMON_REGIONS, avatarOfFlag, flagOf, flagURL, guessRegions, regionName, searchRegions } from "../lib/flags";
import { ServerAvatar } from "./widgets";

// 服务器的头像设置：默认是名称的缩写，也可以选一面国家或地区的旗帜。
// AvatarButton 放在表单里显示当前的头像，点它展开 AvatarPanel 选择。

export function AvatarButton({ name, value, open, onToggle }: { name: string; value: string; open: boolean; onToggle: () => void }) {
  const flag = flagOf(value);
  return (
    <button
      type="button"
      onClick={onToggle}
      title={flag ? `头像：${regionName(flag)}的旗帜，点击更换` : "头像：名称缩写，点击换成国旗"}
      data-avatar-button
      className={cn("flex h-[34px] w-[34px] items-center justify-center rounded-[10px] transition-shadow hover:ring-2 hover:ring-accent/40", open && "ring-2 ring-accent/60")}
    >
      <ServerAvatar name={name || "?"} avatar={value} size={34} />
    </button>
  );
}

function FlagChip({ code, active, onPick }: { code: string; active: boolean; onPick: (code: string) => void }) {
  return (
    <button
      type="button"
      onClick={() => onPick(code)}
      data-flag={code}
      className={cn(
        "inline-flex h-7 shrink-0 items-center gap-1.5 rounded-lg border pr-2 pl-1 text-[12px] transition-colors",
        active ? "border-accent/60 bg-accent/12 text-fg" : "border-line2 bg-panel text-fg2 hover:border-accent/40 hover:text-fg",
      )}
    >
      <img src={flagURL(code)} alt="" draggable={false} className="h-[18px] w-[18px] rounded-[5px] outline-1 -outline-offset-1 outline-line2" />
      {regionName(code)}
    </button>
  );
}

/** guess 是用来猜所在地的文字（服务器的名称、分组、标签） */
export function AvatarPanel({ name, value, guess, onChange, onClose }: { name: string; value: string; guess: string; onChange: (v: string) => void; onClose: () => void }) {
  const [q, setQ] = useState("");
  const current = flagOf(value);
  const guessed = useMemo(() => guessRegions(guess).slice(0, 4), [guess]);
  const kw = q.trim();
  const list = useMemo(() => searchRegions(q), [q]);
  const pick = (v: string) => {
    onChange(v);
    onClose();
  };
  const pickFlag = (code: string) => pick(avatarOfFlag(code));
  return (
    <div className="space-y-2.5 rounded-xl border border-line bg-bg2/40 p-3" data-avatar-panel>
      <div className="flex flex-wrap items-center gap-2">
        <button
          type="button"
          onClick={() => pick("")}
          data-avatar-default
          className={cn(
            "inline-flex h-[34px] shrink-0 items-center gap-2 rounded-[10px] border pr-2.5 pl-1 text-[12.5px] transition-colors",
            !current ? "border-accent/60 bg-accent/12 text-fg" : "border-line2 bg-panel text-fg2 hover:border-accent/40 hover:text-fg",
          )}
        >
          <ServerAvatar name={name || "?"} size={26} />
          默认（名称缩写）
          {!current && <Check size={13} className="text-accent" />}
        </button>
        <div className="relative min-w-[180px] flex-1">
          <Search size={14} className="pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2 text-muted" />
          <input
            value={q}
            onChange={(e) => setQ(e.target.value)}
            placeholder="搜索国家或地区：中文、英文或两位代码"
            spellCheck={false}
            data-flag-search
            className="h-[34px] w-full rounded-[10px] border border-line2 bg-bg2 pr-3 pl-8 text-[13px] text-fg outline-none placeholder:text-muted/70 focus:border-accent/60 focus:ring-[3px] focus:ring-accent/15"
          />
        </div>
      </div>
      {!kw && (
        <div className="space-y-1.5">
          {guessed.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5" data-flag-guess>
              <span className="w-[52px] shrink-0 text-[11.5px] text-muted">猜你想选</span>
              {guessed.map((c) => (
                <FlagChip key={c} code={c} active={current === c} onPick={pickFlag} />
              ))}
            </div>
          )}
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="w-[52px] shrink-0 text-[11.5px] text-muted">常用</span>
            {COMMON_REGIONS.filter((c) => flagURL(c)).map((c) => (
              <FlagChip key={c} code={c} active={current === c} onPick={pickFlag} />
            ))}
          </div>
        </div>
      )}
      <div className="grid max-h-[176px] grid-cols-[repeat(auto-fill,minmax(128px,1fr))] gap-1 overflow-y-auto rounded-lg border border-line bg-bg2/60 p-1" data-flag-list>
        {list.length === 0 && <div className="col-span-full py-6 text-center text-[12.5px] text-muted">没有找到这个国家或地区</div>}
        {list.map((r) => (
          <button
            key={r.code}
            type="button"
            onClick={() => pickFlag(r.code)}
            title={`${r.name} · ${r.en} · ${r.code}`}
            data-flag={r.code}
            className={cn("flex h-8 min-w-0 items-center gap-2 rounded-md px-1.5 text-left text-[12.5px] transition-colors", current === r.code ? "bg-accent/12 text-fg" : "text-fg2 hover:bg-panel2 hover:text-fg")}
          >
            <img src={flagURL(r.code)} alt="" draggable={false} className="h-5 w-5 shrink-0 rounded-[5px] outline-1 -outline-offset-1 outline-line2" />
            <span className="truncate">{r.name}</span>
          </button>
        ))}
      </div>
    </div>
  );
}
