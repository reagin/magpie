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
import { GripVertical } from "lucide-react";
import { cn } from "cn";

type SortableItemProps = { id: string; children: (grip: ReactNode, dragging: boolean) => ReactNode; label: string };

function SortableItem({ id, children, label }: SortableItemProps) {
  const { attributes, listeners, setNodeRef, setActivatorNodeRef, transform, transition, isDragging } = useSortable({ id });
  const style: CSSProperties = {
    transform: CSS.Translate.toString(transform),
    // what is dragged follows the pointer as it is, the rest ease aside
    transition: isDragging ? undefined : transition,
    position: "relative",
    zIndex: isDragging ? 10 : undefined,
  };
  const grip = (
    <button
      ref={setActivatorNodeRef}
      type="button"
      aria-label={`拖动以调整${label}的顺序`}
      className={cn(
        "-ml-1 inline-flex size-6 shrink-0 touch-none items-center justify-center rounded-sm border border-transparent text-text-faint outline-none hover:text-muted-foreground focus-visible:border-primary",
        isDragging ? "cursor-grabbing" : "cursor-grab",
      )}
      {...attributes}
      {...listeners}
    >
      <GripVertical className="size-4" aria-hidden />
    </button>
  );
  return (
    <div ref={setNodeRef} style={style} className={cn(isDragging && "bg-card shadow-popover")}>
      {children(grip, isDragging)}
    </div>
  );
}

// SortableList is a list reordered by dragging each row's grip, which the
// keyboard can pick up too (space, the arrow keys, space again). The new
// order shows at once and goes to onReorder, with the row moved and its new
// place; it follows ids again when they change, from the server's answer.
export function SortableList({ ids, onReorder, renderItem, itemLabel, className }: { ids: string[]; onReorder: (ids: string[], moved: { id: string; index: number }) => void; renderItem: (id: string, grip: ReactNode, dragging: boolean) => ReactNode; itemLabel: (id: string) => string; className?: string }) {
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
              {(grip, dragging) => renderItem(id, grip, dragging)}
            </SortableItem>
          ))}
        </div>
      </SortableContext>
    </DndContext>
  );
}
