import type { CSSProperties, ReactNode } from "react";
import { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import {
  DndContext,
  DragOverlay,
  KeyboardSensor,
  PointerSensor,
  closestCenter,
  useSensor,
  useSensors,
  type DragEndEvent,
  type DropAnimation,
} from "@dnd-kit/core";
import { restrictToVerticalAxis, restrictToWindowEdges } from "@dnd-kit/modifiers";
import { SortableContext, arrayMove, rectSortingStrategy, sortableKeyboardCoordinates, useSortable, verticalListSortingStrategy } from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { useArrive, type Arrive } from "@/hooks/use-arrive";
import { cn } from "cn";

// Handle wraps what picks the row up: magpie's rows are dragged by their
// logo (DESIGN.md).
export type Handle = (child: ReactNode) => ReactNode;

type SortableItemProps = { id: string; children: (handle: Handle, dragging: boolean) => ReactNode; label: string; arrive: (el: HTMLElement | null) => void };

// SortableItem is a row in its place: while it is dragged it stays there
// faint, moving to where it would land, and its copy follows the pointer
// above the page (SortableList's overlay).
function SortableItem({ id, children, label, arrive }: SortableItemProps) {
  const { attributes, listeners, setNodeRef, setActivatorNodeRef, transform, transition, isDragging } = useSortable({ id });
  const style: CSSProperties = {
    transform: CSS.Translate.toString(transform),
    transition,
    position: "relative",
  };
  const handle: Handle = (child) => (
    <button
      ref={setActivatorNodeRef}
      type="button"
      aria-label={`拖动以调整${label}的顺序`}
      className={cn("inline-flex shrink-0 touch-none items-center justify-center rounded-xs outline-none focus-visible:ring-1 focus-visible:ring-primary", isDragging ? "cursor-grabbing" : "cursor-grab")}
      {...attributes}
      {...listeners}
    >
      {child}
    </button>
  );
  return (
    <div
      ref={(el) => {
        setNodeRef(el);
        arrive(el);
      }}
      style={style}
      className={cn(isDragging && "opacity-40")}
    >
      {children(handle, isDragging)}
    </div>
  );
}

// the copy's grip: shown, never picked up again
const heldHandle: Handle = (child) => <span className="inline-flex shrink-0 cursor-grabbing items-center justify-center">{child}</span>;

// the copy settles into the row's new place on the motion curve, at once
// when the system asks for less motion
const settle: DropAnimation | null = window.matchMedia("(prefers-reduced-motion: reduce)").matches
  ? null
  : { duration: 200, easing: "cubic-bezier(.16, 1, .3, 1)" };

// SortableList is a list reordered by dragging each row's grip, which the
// keyboard can pick up too (space, the arrow keys, space again). The row
// picked up follows the pointer 1:1 above everything else, up and down
// anywhere in the window, so neither the list's edges nor a scroll region
// clip it; a scroll region under it scrolls on near its edges. The new
// order shows at once and goes to onReorder, with the row moved and its new
// place; it follows ids again when they change, from the server's answer.
// A row added after the list was first read eases in (useArrive). grid
// lays the items out as cards in a grid (className's), each dragged
// anywhere in it and drawn by itself, its own border and all.
export function SortableList({ ids, onReorder, renderItem, itemLabel, arrive, grid, className }: { ids: string[]; onReorder: (ids: string[], moved: { id: string; index: number }) => void; renderItem: (id: string, handle: Handle, dragging: boolean) => ReactNode; itemLabel: (id: string) => string; arrive?: Arrive; grid?: boolean; className?: string }) {
  const [order, setOrder] = useState(ids);
  const [held, setHeld] = useState<string | null>(null);
  useEffect(() => setOrder(ids), [ids]);
  // a page whose list gives way to an empty state when it has no rows
  // gives its own, read with the page; else the ids it is drawn with
  const own = useArrive(ids);
  const arriving = arrive ?? own;
  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 4 } }),
    useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
  );
  const onDragEnd = ({ active, over }: DragEndEvent) => {
    setHeld(null);
    if (!over || active.id === over.id) return;
    const to = order.indexOf(String(over.id));
    const next = arrayMove(order, order.indexOf(String(active.id)), to);
    setOrder(next);
    onReorder(next, { id: String(active.id), index: to });
  };
  return (
    <DndContext
      sensors={sensors}
      collisionDetection={closestCenter}
      onDragStart={({ active }) => setHeld(String(active.id))}
      onDragCancel={() => setHeld(null)}
      onDragEnd={onDragEnd}
    >
      <SortableContext items={order} strategy={grid ? rectSortingStrategy : verticalListSortingStrategy}>
        <div className={className}>
          {order.map((id) => (
            <SortableItem key={id} id={id} label={itemLabel(id)} arrive={arriving(id)}>
              {(handle, dragging) => renderItem(id, handle, dragging)}
            </SortableItem>
          ))}
        </div>
      </SortableContext>
      {/* in the page's body, above dialogs too: no ancestor's overflow or transform holds it */}
      {createPortal(
        <DragOverlay modifiers={grid ? [restrictToWindowEdges] : [restrictToVerticalAxis, restrictToWindowEdges]} dropAnimation={settle} zIndex={60}>
          {held && (
            <div className={cn("pointer-events-none overflow-hidden rounded-card shadow-popover", !grid && "border bg-card")}>
              {renderItem(held, heldHandle, true)}
            </div>
          )}
        </DragOverlay>,
        document.body,
      )}
    </DndContext>
  );
}
