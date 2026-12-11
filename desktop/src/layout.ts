import type { RoleId, Layout } from "./protocol";
export type { Layout } from "./protocol";

export type Axis = "horizontal" | "vertical";
export type Bounds = { x: number; y: number; width: number; height: number };
export function splitLeaf(
  tree: Layout,
  target: RoleId,
  roleId: RoleId,
  axis: Axis,
): Layout {
  if (tree.kind === "leaf")
    return tree.roleId === target
      ? {
          kind: "split",
          id: crypto.randomUUID(),
          axis,
          ratio: 0.5,
          first: tree,
          second: { kind: "leaf", roleId },
        }
      : tree;
  return {
    ...tree,
    first: splitLeaf(tree.first, target, roleId, axis),
    second: splitLeaf(tree.second, target, roleId, axis),
  };
}
export function removeLeaf(tree: Layout | null, roleId: RoleId): Layout | null {
  if (!tree) return null;
  if (tree.kind === "leaf") return tree.roleId === roleId ? null : tree;
  const first = removeLeaf(tree.first, roleId),
    second = removeLeaf(tree.second, roleId);
  return first && second ? { ...tree, first, second } : (first ?? second);
}
export function setRatio(tree: Layout, id: string, ratio: number): Layout {
  if (tree.kind === "leaf") return tree;
  return tree.id === id
    ? { ...tree, ratio: Math.max(0.15, Math.min(0.85, ratio)) }
    : {
        ...tree,
        first: setRatio(tree.first, id, ratio),
        second: setRatio(tree.second, id, ratio),
      };
}
export function arrange(
  tree: Layout | null,
  bounds: Bounds = { x: 0, y: 0, width: 100, height: 100 },
): {
  panes: Map<RoleId, Bounds>;
  dividers: { id: string; axis: Axis; ratio: number; bounds: Bounds }[];
} {
  const panes = new Map<RoleId, Bounds>();
  const dividers: { id: string; axis: Axis; ratio: number; bounds: Bounds }[] =
    [];
  function visit(node: Layout, area: Bounds) {
    if (node.kind === "leaf") {
      panes.set(node.roleId, area);
      return;
    }
    dividers.push({
      id: node.id,
      axis: node.axis,
      ratio: node.ratio,
      bounds: area,
    });
    if (node.axis === "horizontal") {
      visit(node.first, { ...area, width: area.width * node.ratio });
      visit(node.second, {
        ...area,
        x: area.x + area.width * node.ratio,
        width: area.width * (1 - node.ratio),
      });
    } else {
      visit(node.first, { ...area, height: area.height * node.ratio });
      visit(node.second, {
        ...area,
        y: area.y + area.height * node.ratio,
        height: area.height * (1 - node.ratio),
      });
    }
  }
  if (tree) visit(tree, bounds);
  return { panes, dividers };
}
