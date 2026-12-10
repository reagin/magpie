import type { CSSProperties, ReactNode } from "react";
import { useEffect, useState } from "react";
import {
  DndContext,
  KeyboardSensor,
  PointerSensor,
  closestCenter,
  useSensor,
  useSensors,
  type DragEndEvent,
} from "@dnd-kit/core";
import { restrictToVerticalAxis, restrictToParentElement } from "@dnd-kit/modifiers";
import { SortableContext, arrayMove, sortableKeyboardCoordinates, useSortable, verticalListSortingStrategy } from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { cn } from "cn";

// Handle wraps what picks the row up: magpie's rows are dragged by their
// logo (DESIGN.md).
export type Handle = (child: ReactNode) => ReactNode;

type SortableItemProps = { id: string; children: (handle: Handle, dragging: boolean) => ReactNode; label: string };

function SortableItem({ id, children, label }: SortableItemProps) {
  const { attributes, listeners, setNodeRef, setActivatorNodeRef, transform, transition, isDragging } = useSortable({ id });
  const style: CSSProperties = {
    transform: CSS.Translate.toString(transform),
    // what is dragged follows the pointer as it is, the rest ease aside
    transition: isDragging ? undefined : transition,
    position: "relative",
    zIndex: isDragging ? 10 : undefined,
  };
  const handle: Handle = (child) => (
    <button
      ref={setActivatorNodeRef}
      type="button"
      aria-label={`拖动以调整${label}的顺序`}
      title="拖动排序"
      className={cn("inline-flex shrink-0 touch-none items-center justify-center rounded-xs outline-none focus-visible:ring-1 focus-visible:ring-primary", isDragging ? "cursor-grabbing" : "cursor-grab")}
      {...attributes}
      {...listeners}
    >
      {child}
    </button>
  );
  return (
    <div ref={setNodeRef} style={style} className={cn(isDragging && "bg-card shadow-[0_6px_18px_rgba(20,22,30,.12),0_0_0_1px_var(--border)]")}>
      {children(handle, isDragging)}
    </div>
  );
}

// SortableList is a list reordered by dragging each row's grip, which the
// keyboard can pick up too (space, the arrow keys, space again). The new
// order shows at once and goes to onReorder, with the row moved and its new
// place; it follows ids again when they change, from the server's answer.
export function SortableList({ ids, onReorder, renderItem, itemLabel, className }: { ids: string[]; onReorder: (ids: string[], moved: { id: string; index: number }) => void; renderItem: (id: string, handle: Handle, dragging: boolean) => ReactNode; itemLabel: (id: string) => string; className?: string }) {
  const [order, setOrder] = useState(ids);
  useEffect(() => setOrder(ids), [ids]);
  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 4 } }),
    useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
  );
  const onDragEnd = ({ active, over }: DragEndEvent) => {
    if (!over || active.id === over.id) return;
    const to = order.indexOf(String(over.id));
    const next = arrayMove(order, order.indexOf(String(active.id)), to);
    setOrder(next);
    onReorder(next, { id: String(active.id), index: to });
  };
  return (
    <DndContext sensors={sensors} collisionDetection={closestCenter} modifiers={[restrictToVerticalAxis, restrictToParentElement]} onDragEnd={onDragEnd}>
      <SortableContext items={order} strategy={verticalListSortingStrategy}>
        <div className={className}>
          {order.map((id) => (
            <SortableItem key={id} id={id} label={itemLabel(id)}>
              {(handle, dragging) => renderItem(id, handle, dragging)}
            </SortableItem>
          ))}
        </div>
      </SortableContext>
    </DndContext>
  );
}
