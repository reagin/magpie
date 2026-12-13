import { useEffect, useRef, useState, type KeyboardEvent, type PointerEvent, type WheelEvent } from "react";
import { RotateCcw, RotateCw, ZoomIn, ZoomOut } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cropPicture, turnPicture } from "@/utils/avatar-image";

// the frame's edge on the page, the size the avatar is sent at
const frame = 256;
const most = 4;

type Spot = { x: number; y: number };

// AvatarDialog crops a picked picture to the avatar: the picture moves
// under a round frame, dragged or by the arrow keys, grows with the
// slider, the wheel or + and −, and turns a quarter at a time; saving
// sends the square under the frame. src is the caller's; the turned
// copies made here are let go here.
export function AvatarDialog({ src, busy, onCancel, onSave }: { src: string; busy: boolean; onCancel: () => void; onSave: (dataURL: string) => void }) {
  const [pic, setPic] = useState(src);
  const [size, setSize] = useState<{ w: number; h: number } | null>(null);
  const [zoom, setZoom] = useState(1);
  const [at, setAt] = useState<Spot>({ x: 0, y: 0 });
  const drag = useRef<{ from: Spot; was: Spot } | null>(null);
  const [dragging, setDragging] = useState(false);

  useEffect(() => () => {
    if (pic !== src) URL.revokeObjectURL(pic);
  }, [pic, src]);

  // the picture's scale: zoom 1 covers the frame with its shorter edge
  const scale = size ? (frame / Math.min(size.w, size.h)) * zoom : 1;
  const w = size ? size.w * scale : frame;
  const h = size ? size.h * scale : frame;
  // the picture always covers the frame
  const clamp = (p: Spot, ww = w, hh = h): Spot => ({
    x: Math.max(-(ww - frame) / 2, Math.min((ww - frame) / 2, p.x)),
    y: Math.max(-(hh - frame) / 2, Math.min((hh - frame) / 2, p.y)),
  });
  const zoomTo = (z: number) => {
    const next = Math.max(1, Math.min(most, z));
    if (!size) return setZoom(next);
    const s = (frame / Math.min(size.w, size.h)) * next;
    // the point under the frame's centre stays there
    setAt((p) => clamp({ x: (p.x * next) / zoom, y: (p.y * next) / zoom }, size.w * s, size.h * s));
    setZoom(next);
  };

  const down = (e: PointerEvent<HTMLDivElement>) => {
    e.currentTarget.setPointerCapture(e.pointerId);
    drag.current = { from: { x: e.clientX, y: e.clientY }, was: at };
    setDragging(true);
  };
  const move = (e: PointerEvent<HTMLDivElement>) => {
    const d = drag.current;
    if (d) setAt(clamp({ x: d.was.x + e.clientX - d.from.x, y: d.was.y + e.clientY - d.from.y }));
  };
  const up = () => {
    drag.current = null;
    setDragging(false);
  };
  const wheel = (e: WheelEvent<HTMLDivElement>) => zoomTo(zoom * Math.exp(-e.deltaY * 0.002));
  const key = (e: KeyboardEvent<HTMLDivElement>) => {
    const step = e.shiftKey ? 32 : 8;
    const by: Record<string, Spot> = { ArrowLeft: { x: step, y: 0 }, ArrowRight: { x: -step, y: 0 }, ArrowUp: { x: 0, y: step }, ArrowDown: { x: 0, y: -step } };
    if (by[e.key]) setAt((p) => clamp({ x: p.x + by[e.key].x, y: p.y + by[e.key].y }));
    else if (e.key === "+" || e.key === "=") zoomTo(zoom + 0.1);
    else if (e.key === "-") zoomTo(zoom - 0.1);
    else return;
    e.preventDefault();
  };
  const turn = async (way: "left" | "right") => {
    const next = await turnPicture(pic, way);
    setSize(null);
    setZoom(1);
    setAt({ x: 0, y: 0 });
    setPic(next);
  };
  const save = async () => {
    if (!size || busy) return;
    // the frame in the picture's own pixels
    const x = (w / 2 - frame / 2 - at.x) / scale;
    const y = (h / 2 - frame / 2 - at.y) / scale;
    onSave(await cropPicture(pic, x, y, frame / scale));
  };

  const turnButton = (way: "left" | "right") => (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button variant="ghost" size="icon-sm" aria-label={way === "left" ? "向左转" : "向右转"} onClick={() => void turn(way)}>
          {way === "left" ? <RotateCcw /> : <RotateCw />}
        </Button>
      </TooltipTrigger>
      <TooltipContent>{way === "left" ? "向左转" : "向右转"}</TooltipContent>
    </Tooltip>
  );

  return (
    <Dialog open onOpenChange={(o) => !o && onCancel()}>
      <DialogContent className="sm:max-w-sm">
        <DialogHeader>
          <DialogTitle>调整头像</DialogTitle>
          <DialogDescription className="sr-only">拖动图片调整位置，用滑块、滚轮或加减键缩放，方向键也可以移动图片</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col items-center gap-4">
          <div
            role="img"
            aria-label="头像裁剪区域"
            tabIndex={0}
            onPointerDown={down}
            onPointerMove={move}
            onPointerUp={up}
            onPointerCancel={up}
            onWheel={wheel}
            onKeyDown={key}
            className="relative touch-none overflow-hidden rounded-lg bg-foreground/[.06] outline-none select-none focus-visible:ring-1 focus-visible:ring-primary"
            style={{ width: frame, height: frame, cursor: dragging ? "grabbing" : "grab" }}
          >
            <img
              src={pic}
              alt=""
              draggable={false}
              onLoad={(e) => setSize({ w: e.currentTarget.naturalWidth, h: e.currentTarget.naturalHeight })}
              className="pointer-events-none absolute max-w-none"
              style={{ width: w, height: h, left: frame / 2 - w / 2 + at.x, top: frame / 2 - h / 2 + at.y, visibility: size ? undefined : "hidden" }}
            />
            {/* the round part the avatar shows; the frame sits on the
                picture, so its shade is the same in both themes */}
            <span aria-hidden className="pointer-events-none absolute inset-0 rounded-full shadow-[0_0_0_999px_rgba(0,0,0,.5)] ring-1 ring-white/70" />
          </div>
          <div className="flex w-[256px] items-center gap-2 text-muted-foreground">
            <ZoomOut className="size-3.5 shrink-0" aria-hidden />
            <input type="range" min={1} max={most} step={0.01} value={zoom} onChange={(e) => zoomTo(Number(e.target.value))} aria-label="缩放" className="h-1 min-w-0 flex-1 cursor-pointer accent-primary" />
            <ZoomIn className="size-3.5 shrink-0" aria-hidden />
          </div>
        </div>
        <DialogFooter className="flex-row items-center">
          {turnButton("left")}
          {turnButton("right")}
          <span className="flex-1" />
          <Button variant="ghost" onClick={onCancel}>取消</Button>
          <Button aria-busy={busy || undefined} onClick={() => void save()}>{busy ? "保存中…" : "保存头像"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
