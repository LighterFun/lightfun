import type {
  IPrimitivePaneRenderer,
  IPrimitivePaneView,
  ISeriesApi,
  ISeriesPrimitive,
  PrimitivePaneViewZOrder,
  SeriesAttachedParameter,
  SeriesType,
  Time,
} from "lightweight-charts";

export type PositionLabelTone = "positive" | "negative" | "tp" | "neutral";

export interface ChartPositionLabel {
  /** Price coordinate where the horizontal line sits on the Y-axis */
  price: number;
  /** Short prefix label (optional; leave empty for pure amount + % badges) */
  label: string;
  /** Primary formatted value, e.g. "+$5.00 (+48%)" */
  value: string;
  tone: PositionLabelTone;
  /** Optional preferred side relative to the horizontal line; auto-computed if omitted */
  placement?: "above" | "below";
  /** Renders a subtle dashed border for unsent TP/SL draft lines */
  dashed?: boolean;
}

export interface ChartRightAxisTag {
  /** Price coordinate matching the horizontal price line and Y-axis box */
  price: number;
  /** Short label, e.g. "TP", "LONG 3x", "Avg", "SL", "Liq" */
  text: string;
  /** Solid background matching the Y-axis price label */
  bg: string;
  /** High-contrast foreground text color */
  textColor: string;
  /** Optional crisp outer hairline border (used for obsidian-black Avg tag) */
  borderColor?: string;
  /** Optional priority when resolving right-side collisions (higher stays docked to Y-axis) */
  priority?: number;
}

interface ComputedLabel extends ChartPositionLabel {
  y: number;
}

interface ComputedRightTag extends ChartRightAxisTag {
  y: number;
}

interface CornerRadii {
  tl: number;
  tr: number;
  br: number;
  bl: number;
}

const FONT_LABEL = "500 12px 'Space Grotesk', 'Chainzy', sans-serif";
const FONT_VALUE = "600 12px 'Space Grotesk', 'Chainzy', sans-serif";
// Matches Lightweight Charts layout.fontSize (11) & layout.fontFamily identically
const RIGHT_TAG_FONT_SIZE = 11;
const FONT_RIGHT_TAG = `${RIGHT_TAG_FONT_SIZE}px ui-monospace, 'Cascadia Mono', 'SFMono-Regular', Menlo, Consolas, monospace`;

function drawCornerRoundedRect(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  h: number,
  radii: CornerRadii,
): void {
  const maxR = Math.min(w / 2, h / 2);
  const tl = Math.min(radii.tl, maxR);
  const tr = Math.min(radii.tr, maxR);
  const br = Math.min(radii.br, maxR);
  const bl = Math.min(radii.bl, maxR);

  ctx.beginPath();
  ctx.moveTo(x + tl, y);
  ctx.lineTo(x + w - tr, y);
  if (tr > 0) ctx.quadraticCurveTo(x + w, y, x + w, y + tr);
  ctx.lineTo(x + w, y + h - br);
  if (br > 0) ctx.quadraticCurveTo(x + w, y + h, x + w - br, y + h);
  ctx.lineTo(x + bl, y + h);
  if (bl > 0) ctx.quadraticCurveTo(x, y + h, x, y + h - bl);
  ctx.lineTo(x, y + tl);
  if (tl > 0) ctx.quadraticCurveTo(x, y, x + tl, y);
  ctx.closePath();
}

interface PlacedBadge {
  item: ComputedLabel;
  x: number;
  y: number;
  w: number;
  h: number;
  side: "above" | "below";
  labelW: number;
  contentW: number;
}

interface PlacedRightTag {
  item: ComputedRightTag;
  xCenterMedia: number;
  yCenterMedia: number;
  yTopBitmap: number;
  hBitmap: number;
  xBitmap: number;
  wBitmap: number;
  sepBitmap: number;
  dockedRight: boolean;
}

function rectsOverlap(
  ax: number,
  ay: number,
  aw: number,
  ah: number,
  bx: number,
  by: number,
  bw: number,
  bh: number,
): boolean {
  // Exact edge touching (e.g. an "above" badge ending at y and a "below" badge starting at y) does NOT overlap.
  const eps = 0.5;
  return ax < bx + bw - eps && ax + aw > bx + eps && ay < by + bh - eps && ay + ah > by + eps;
}

class PositionLineLabelsRenderer implements IPrimitivePaneRenderer {
  private readonly items: readonly ComputedLabel[];
  private readonly rightTags: readonly ComputedRightTag[];

  constructor(items: readonly ComputedLabel[], rightTags: readonly ComputedRightTag[]) {
    this.items = items;
    this.rightTags = rightTags;
  }

  draw(target: Parameters<IPrimitivePaneRenderer["draw"]>[0]): void {
    if (this.items.length === 0 && this.rightTags.length === 0) return;

    if (this.items.length > 0) {
      target.useMediaCoordinateSpace(({ context: ctx, mediaSize }) => {
        ctx.save();
        ctx.textBaseline = "middle";
        this.drawLeftBadges(ctx, mediaSize);
        ctx.restore();
      });
    }

    if (this.rightTags.length > 0) {
      this.drawRightTags(target);
    }
  }

  private drawLeftBadges(
    ctx: CanvasRenderingContext2D,
    mediaSize: { width: number; height: number },
  ): void {
    if (this.items.length === 0) return;

    const boxHeight = 22;
    const padX = 9;
    const gap = 7;
    const baseLeftX = 26; // Clears the left Markets Dock toggle pill
    const hLaneGap = 6;
    const radius = 4;

    // Keep only visible labels and sort top-to-bottom on screen (ascending Y)
    const visible = this.items
      .filter((it) => it.y >= -boxHeight && it.y <= mediaSize.height + boxHeight)
      .sort((a, b) => a.y - b.y);

    if (visible.length === 0) return;

    // Measure every badge once, then unify width so all left badges align as one clean column
    const measured = visible.map((item) => {
      ctx.font = FONT_LABEL;
      const labelW = item.label ? ctx.measureText(item.label).width : 0;
      ctx.font = FONT_VALUE;
      const valueW = ctx.measureText(item.value).width;
      const contentW = labelW > 0 ? labelW + gap + valueW : valueW;
      const naturalW = Math.ceil(padX * 2 + contentW);
      return { item, labelW, contentW, naturalW };
    });

    const uniformW = Math.max(106, ...measured.map((m) => m.naturalW));
    const count = measured.length;

    // Determine natural side ("above" or "below") for each badge:
    // - Topmost badge sits UP ("above") flush on its line (flat bottom corners)
    // - Bottommost badge hangs DOWN ("below") flush under its line (flat top corners)
    // - Middle badges pick whichever side gives more clearance from neighbors
    const sides: Array<"above" | "below"> = measured.map((m, idx) => {
      if (m.item.placement) return m.item.placement;
      if (count === 1) return "above";
      if (idx === 0) return "above";
      if (idx === count - 1) return "below";
      const distUp = m.item.y - measured[idx - 1].item.y;
      const distDown = measured[idx + 1].item.y - m.item.y;
      return distDown > distUp ? "below" : "above";
    });

    const calcBoxY = (lineY: number, side: "above" | "below"): number => {
      const snapped = Math.round(lineY);
      return side === "below" ? snapped : snapped - boxHeight;
    };

    // Flip cleanly if a badge would clip outside top/bottom of chart pane
    for (let i = 0; i < count; i++) {
      const lineY = measured[i].item.y;
      if (sides[i] === "above" && calcBoxY(lineY, "above") < 2) {
        sides[i] = "below";
      } else if (sides[i] === "below" && calcBoxY(lineY, "below") + boxHeight > mediaSize.height - 2) {
        sides[i] = "above";
      }
    }

    // Place outer anchors (topmost & bottommost) first so they stay anchored at baseLeftX,
    // then place middle badges (flipping side or shifting into a clean right horizontal lane if Y-axis is compressed).
    const placementOrder: number[] = [];
    if (count >= 1) placementOrder.push(0);
    if (count >= 2) placementOrder.push(count - 1);
    for (let i = 1; i < count - 1; i++) {
      placementOrder.push(i);
    }

    const placed: PlacedBadge[] = [];

    for (const idx of placementOrder) {
      const { item, labelW, contentW } = measured[idx];
      const w = uniformW;
      let side = sides[idx];
      let boxY = calcBoxY(item.y, side);

      const collidesAt = (cx: number, cy: number) =>
        placed.some((p) => rectsOverlap(cx, cy, w, boxHeight, p.x, p.y, p.w, p.h));

      if (collidesAt(baseLeftX, boxY)) {
        const altSide: "above" | "below" = side === "above" ? "below" : "above";
        const altY = calcBoxY(item.y, altSide);
        const altInBounds = altY >= 2 && altY + boxHeight <= mediaSize.height - 2;
        if (altInBounds && !collidesAt(baseLeftX, altY)) {
          side = altSide;
          boxY = altY;
        }
      }

      // If still colliding (compressed Y-axis), slide horizontally along its exact own line
      let boxX = baseLeftX;
      let guard = 0;
      while (guard < 12) {
        const blocker = placed.find((p) => rectsOverlap(boxX, boxY, w, boxHeight, p.x, p.y, p.w, p.h));
        if (!blocker) break;
        boxX = blocker.x + blocker.w + hLaneGap;
        guard++;
      }

      const maxLeft = Math.max(baseLeftX, mediaSize.width - w - 84);
      if (boxX > maxLeft) boxX = maxLeft;

      placed.push({ item, x: boxX, y: boxY, w, h: boxHeight, side, labelW, contentW });
    }

    for (const b of placed) {
      const palette =
        b.item.tone === "tp"
          ? {
              bg: "rgba(6, 25, 32, 0.94)",
              border: "rgba(56, 232, 255, 0.54)",
              valueColor: "#4ef0ff",
            }
          : b.item.tone === "positive"
            ? {
                bg: "rgba(10, 24, 19, 0.94)",
                border: "rgba(46, 230, 163, 0.48)",
                valueColor: "#3cffb2",
              }
            : b.item.tone === "negative"
              ? {
                  bg: "rgba(28, 11, 17, 0.94)",
                  border: "rgba(239, 71, 96, 0.54)",
                  valueColor: "#ff6678",
                }
              : {
                  bg: "rgba(15, 17, 26, 0.94)",
                  border: "rgba(255, 255, 255, 0.2)",
                  valueColor: "#d5d8e2",
                };

      // Line-docked corner geometry:
      // - "above": bottom corners sharp 90° flush on the line, top corners rounded
      // - "below": top corners sharp 90° flush on the line, bottom corners rounded
      const radii: CornerRadii =
        b.side === "above"
          ? { tl: radius, tr: radius, br: 0, bl: 0 }
          : { tl: 0, tr: 0, br: radius, bl: radius };

      drawCornerRoundedRect(ctx, b.x + 0.5, b.y + 0.5, b.w, b.h, radii);
      ctx.fillStyle = palette.bg;
      ctx.fill();
      ctx.lineWidth = 1;
      ctx.strokeStyle = palette.border;
      if (b.item.dashed) {
        ctx.setLineDash([4, 3]);
      } else {
        ctx.setLineDash([]);
      }
      ctx.stroke();
      ctx.setLineDash([]);

      const midY = b.y + b.h / 2 + 0.5;
      // Horizontally center content inside the uniform-width badge
      let textX = b.x + (b.w - b.contentW) / 2;

      if (b.item.label) {
        ctx.font = FONT_LABEL;
        ctx.fillStyle = "#9ea3b4";
        ctx.fillText(b.item.label, textX, midY);
        textX += b.labelW + gap;
      }

      ctx.font = FONT_VALUE;
      ctx.fillStyle = palette.valueColor;
      ctx.fillText(b.item.value, textX, midY);
    }
  }

  private drawRightTags(target: Parameters<IPrimitivePaneRenderer["draw"]>[0]): void {
    if (this.rightTags.length === 0) return;

    // Exact match to Lightweight Charts v5 CustomPriceLinePriceAxisView geometry:
    // paddingTop = paddingBottom = (2.5 / 12) * fontSize, radius = 2 * horizontalPixelRatio
    const paddingTop = (2.5 / 12) * RIGHT_TAG_FONT_SIZE;
    const totalHeightMedia = RIGHT_TAG_FONT_SIZE + paddingTop * 2;
    const padX = 6;
    const hGapMedia = 3;

    let uniformWMedia = 56;
    let visible: ComputedRightTag[] = [];

    // 1. Measure text in media coordinates with the exact same font as the Y-axis price labels
    target.useMediaCoordinateSpace(({ context: ctx, mediaSize }) => {
      visible = this.rightTags
        .filter((t) => t.y >= -totalHeightMedia && t.y <= mediaSize.height + totalHeightMedia)
        .sort((a, b) => (b.priority ?? 0) - (a.priority ?? 0) || a.y - b.y);
      if (visible.length === 0) return;
      ctx.save();
      ctx.font = FONT_RIGHT_TAG;
      for (const item of visible) {
        const naturalW = Math.ceil(ctx.measureText(item.text).width + padX * 2);
        if (naturalW > uniformWMedia) uniformWMedia = naturalW;
      }
      ctx.restore();
    });

    if (visible.length === 0) return;

    const placed: PlacedRightTag[] = [];

    // 2. Draw pill backgrounds in bitmap coordinate space (exact pixel parity with PriceAxisViewRenderer)
    target.useBitmapCoordinateSpace(
      ({ context: ctx, bitmapSize, mediaSize, horizontalPixelRatio, verticalPixelRatio }) => {
        const tickHeightBitmap = Math.max(1, Math.floor(verticalPixelRatio));
        let hBitmap = Math.round(totalHeightMedia * verticalPixelRatio);
        if (hBitmap % 2 !== tickHeightBitmap % 2) {
          hBitmap += 1;
        }
        const wBitmap = Math.round(uniformWMedia * horizontalPixelRatio);
        const hGapBitmap = Math.round(hGapMedia * horizontalPixelRatio);
        const sepBitmap = Math.max(1, Math.floor(horizontalPixelRatio));
        const radiusBitmap = 2 * horizontalPixelRatio;

        for (const item of visible) {
          const yMidBitmap =
            Math.round(item.y * verticalPixelRatio) - Math.floor(verticalPixelRatio * 0.5);
          const yTopBitmap = Math.floor(yMidBitmap + tickHeightBitmap / 2 - hBitmap / 2);

          let xBitmap = bitmapSize.width - wBitmap;
          let dockedRight = true;

          // If compressed Y-axis causes vertical overlap with a higher-priority tag, shift cleanly left
          let guard = 0;
          while (guard < 8) {
            const blocker = placed.find((p) =>
              rectsOverlap(xBitmap, yTopBitmap, wBitmap, hBitmap, p.xBitmap, p.yTopBitmap, p.wBitmap, p.hBitmap),
            );
            if (!blocker) break;
            xBitmap = blocker.xBitmap - wBitmap - hGapBitmap;
            dockedRight = false;
            guard++;
          }

          const minXBitmap = Math.round(4 * horizontalPixelRatio);
          if (xBitmap < minXBitmap) xBitmap = minXBitmap;

          const xMedia = xBitmap / horizontalPixelRatio;
          const wMedia = wBitmap / horizontalPixelRatio;
          const sepUsedBitmap = dockedRight ? sepBitmap : 0;
          const sepMedia = sepUsedBitmap / horizontalPixelRatio;

          placed.push({
            item,
            xCenterMedia: xMedia + (wMedia - sepMedia) / 2,
            yCenterMedia: (yTopBitmap + hBitmap / 2) / verticalPixelRatio,
            yTopBitmap,
            hBitmap,
            xBitmap,
            wBitmap,
            sepBitmap: sepUsedBitmap,
            dockedRight,
          });
        }

        ctx.save();
        for (const tag of placed) {
          const radii: CornerRadii = tag.dockedRight
            ? { tl: radiusBitmap, tr: 0, br: 0, bl: radiusBitmap }
            : { tl: radiusBitmap, tr: radiusBitmap, br: radiusBitmap, bl: radiusBitmap };

          drawCornerRoundedRect(ctx, tag.xBitmap, tag.yTopBitmap, tag.wBitmap, tag.hBitmap, radii);
          ctx.fillStyle = tag.item.bg;
          ctx.fill();

          if (tag.item.borderColor) {
            drawCornerRoundedRect(
              ctx,
              tag.xBitmap + 0.5,
              tag.yTopBitmap + 0.5,
              tag.wBitmap - 1,
              tag.hBitmap - 1,
              radii,
            );
            ctx.lineWidth = Math.max(1, Math.floor(horizontalPixelRatio));
            ctx.strokeStyle = tag.item.borderColor;
            ctx.stroke();
          }

          // Exact 1px pane-background separator between tag and Y-axis price value box (matching Lightweight Charts)
          if (tag.dockedRight) {
            ctx.fillStyle = "#06060c";
            ctx.fillRect(
              bitmapSize.width - tag.sepBitmap,
              tag.yTopBitmap,
              tag.sepBitmap,
              tag.hBitmap,
            );
          }
        }
        ctx.restore();
        void mediaSize;
      },
    );

    // 3. Draw text in media coordinate space (exact same font & baseline as Lightweight Charts Y-axis labels)
    target.useMediaCoordinateSpace(({ context: ctx }) => {
      ctx.save();
      ctx.font = FONT_RIGHT_TAG;
      ctx.textAlign = "center";
      ctx.textBaseline = "middle";
      for (const tag of placed) {
        ctx.fillStyle = tag.item.textColor;
        ctx.fillText(tag.item.text, tag.xCenterMedia, tag.yCenterMedia + 0.5);
      }
      ctx.restore();
    });
  }
}

class PositionLineLabelsPaneView implements IPrimitivePaneView {
  private computedLeft: ComputedLabel[] = [];
  private computedRight: ComputedRightTag[] = [];

  update(
    labels: readonly ChartPositionLabel[],
    rightTags: readonly ChartRightAxisTag[],
    series: ISeriesApi<SeriesType, Time> | null,
  ): void {
    if (!series || (labels.length === 0 && rightTags.length === 0)) {
      this.computedLeft = [];
      this.computedRight = [];
      return;
    }

    const nextLeft: ComputedLabel[] = [];
    for (const item of labels) {
      if (!Number.isFinite(item.price) || item.price <= 0) continue;
      const coord = series.priceToCoordinate(item.price);
      if (coord === null || !Number.isFinite(coord)) continue;
      nextLeft.push({ ...item, y: coord });
    }

    const nextRight: ComputedRightTag[] = [];
    for (const tag of rightTags) {
      if (!Number.isFinite(tag.price) || tag.price <= 0) continue;
      const coord = series.priceToCoordinate(tag.price);
      if (coord === null || !Number.isFinite(coord)) continue;
      nextRight.push({ ...tag, y: coord });
    }

    this.computedLeft = nextLeft;
    this.computedRight = nextRight;
  }

  zOrder(): PrimitivePaneViewZOrder {
    return "top";
  }

  renderer(): IPrimitivePaneRenderer | null {
    if (this.computedLeft.length === 0 && this.computedRight.length === 0) return null;
    return new PositionLineLabelsRenderer(this.computedLeft, this.computedRight);
  }
}

/**
 * Reusable Lightweight Charts v5 series primitive that renders:
 * - Left line-docked uniform-width position / TP / SL PnL badges with anti-overlap
 * - Right Y-axis uniform-width color-coded price tags (TP, LONG 3x, Avg, SL, Liq)
 */
export class PositionLineLabelsPrimitive implements ISeriesPrimitive<Time> {
  private series: ISeriesApi<SeriesType, Time> | null = null;
  private requestUpdateFn: (() => void) | null = null;
  private labels: readonly ChartPositionLabel[] = [];
  private rightTags: readonly ChartRightAxisTag[] = [];
  private readonly view = new PositionLineLabelsPaneView();
  private readonly views: readonly IPrimitivePaneView[];

  constructor() {
    this.views = [this.view];
  }

  attached(param: SeriesAttachedParameter<Time, SeriesType>): void {
    this.series = param.series;
    this.requestUpdateFn = param.requestUpdate;
    this.updateAllViews();
  }

  detached(): void {
    this.series = null;
    this.requestUpdateFn = null;
  }

  setLabels(
    labels: readonly ChartPositionLabel[],
    rightTags: readonly ChartRightAxisTag[] = [],
  ): void {
    this.labels = labels;
    this.rightTags = rightTags;
    this.updateAllViews();
    this.requestUpdateFn?.();
  }

  updateAllViews(): void {
    this.view.update(this.labels, this.rightTags, this.series);
  }

  paneViews(): readonly IPrimitivePaneView[] {
    return this.views;
  }
}
