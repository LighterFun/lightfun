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

export type PositionLabelTone = "positive" | "negative" | "neutral";

export interface ChartPositionLabel {
  /** Price coordinate where the horizontal line sits on the Y-axis */
  price: number;
  /** Short prefix label, e.g. "PnL" or "LONG 5x" */
  label: string;
  /** Primary formatted value, e.g. "-$2,242.52 (-4.82%)" */
  value: string;
  tone: PositionLabelTone;
  /** Vertical placement relative to the price coordinate (default: "above") */
  placement?: "above" | "center";
  /** Renders a subtle dashed border for live TP/SL draft preview lines */
  dashed?: boolean;
}

interface ComputedLabel extends ChartPositionLabel {
  y: number;
}

const FONT_LABEL = "500 12px 'Space Grotesk', 'Chainzy', sans-serif";
const FONT_VALUE = "600 12px 'Space Grotesk', 'Chainzy', sans-serif";

function drawRoundedRect(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  h: number,
  r: number,
): void {
  const radius = Math.min(r, w / 2, h / 2);
  ctx.beginPath();
  ctx.moveTo(x + radius, y);
  ctx.lineTo(x + w - radius, y);
  ctx.quadraticCurveTo(x + w, y, x + w, y + radius);
  ctx.lineTo(x + w, y + h - radius);
  ctx.quadraticCurveTo(x + w, y + h, x + w - radius, y + h);
  ctx.lineTo(x + radius, y + h);
  ctx.quadraticCurveTo(x, y + h, x, y + h - radius);
  ctx.lineTo(x, y + radius);
  ctx.quadraticCurveTo(x, y, x + radius, y);
  ctx.closePath();
}

class PositionLineLabelsRenderer implements IPrimitivePaneRenderer {
  private readonly items: readonly ComputedLabel[];

  constructor(items: readonly ComputedLabel[]) {
    this.items = items;
  }

  draw(target: Parameters<IPrimitivePaneRenderer["draw"]>[0]): void {
    if (this.items.length === 0) return;

    target.useMediaCoordinateSpace(({ context: ctx, mediaSize }) => {
      const boxHeight = 22;
      const padLeft = 8;
      const padRight = 8;
      const gap = 7;
      const leftX = 14;

      ctx.save();
      ctx.textBaseline = "middle";

      for (const item of this.items) {
        if (item.y < -boxHeight || item.y > mediaSize.height + boxHeight) continue;

        ctx.font = FONT_LABEL;
        const labelW = item.label ? ctx.measureText(item.label).width : 0;
        ctx.font = FONT_VALUE;
        const valueW = ctx.measureText(item.value).width;

        const contentW = labelW > 0 ? labelW + gap + valueW : valueW;
        const boxW = Math.ceil(padLeft + contentW + padRight);

        const placement = item.placement ?? "above";
        let boxY =
          placement === "center"
            ? Math.round(item.y - boxHeight / 2)
            : Math.round(item.y - boxHeight - 4);

        // If anchored at the very top of the pane, place neatly below the line so it never clips
        if (boxY < 4) {
          boxY = Math.round(item.y + 4);
        }
        if (boxY + boxHeight > mediaSize.height - 4) {
          boxY = Math.max(4, Math.round(mediaSize.height - boxHeight - 4));
        }

        const palette =
          item.tone === "positive"
            ? {
                bg: "rgba(10, 24, 19, 0.92)",
                border: "rgba(60, 255, 178, 0.42)",
                accent: "#3cffb2",
                valueColor: "#3cffb2",
              }
            : item.tone === "negative"
              ? {
                  bg: "rgba(28, 11, 17, 0.92)",
                  border: "rgba(255, 51, 92, 0.48)",
                  accent: "#ff335c",
                  valueColor: "#ff5c7c",
                }
              : {
                  bg: "rgba(15, 17, 26, 0.92)",
                  border: "rgba(255, 255, 255, 0.16)",
                  accent: "#8a8f9e",
                  valueColor: "#d5d8e2",
                };

        // Clean badge surface + crisp border (no heavy left vertical bar)
        drawRoundedRect(ctx, leftX + 0.5, boxY + 0.5, boxW, boxHeight, 4);
        ctx.fillStyle = palette.bg;
        ctx.fill();
        ctx.lineWidth = 1;
        ctx.strokeStyle = palette.border;
        if (item.dashed) {
          ctx.setLineDash([4, 3]);
        } else {
          ctx.setLineDash([]);
        }
        ctx.stroke();
        ctx.setLineDash([]);

        const midY = boxY + boxHeight / 2 + 0.5;
        let textX = leftX + padLeft;

        if (item.label) {
          ctx.font = FONT_LABEL;
          ctx.fillStyle = "#9ea3b4";
          ctx.fillText(item.label, textX, midY);
          textX += labelW + gap;
        }

        ctx.font = FONT_VALUE;
        ctx.fillStyle = palette.valueColor;
        ctx.fillText(item.value, textX, midY);
      }

      ctx.restore();
    });
  }
}

class PositionLineLabelsPaneView implements IPrimitivePaneView {
  private computed: ComputedLabel[] = [];

  update(labels: readonly ChartPositionLabel[], series: ISeriesApi<SeriesType, Time> | null): void {
    if (!series || labels.length === 0) {
      this.computed = [];
      return;
    }

    const next: ComputedLabel[] = [];
    for (const item of labels) {
      if (!Number.isFinite(item.price) || item.price <= 0) continue;
      const coord = series.priceToCoordinate(item.price);
      if (coord === null || !Number.isFinite(coord)) continue;
      next.push({ ...item, y: coord });
    }
    this.computed = next;
  }

  zOrder(): PrimitivePaneViewZOrder {
    return "top";
  }

  renderer(): IPrimitivePaneRenderer | null {
    if (this.computed.length === 0) return null;
    return new PositionLineLabelsRenderer(this.computed);
  }
}

/**
 * Reusable Lightweight Charts v5 series primitive that renders live left-aligned
 * position labels (such as active unrealized PnL) anchored directly to price levels.
 * Designed to work both for Perp-Backed token positions and future user Spot/Perp positions.
 */
export class PositionLineLabelsPrimitive implements ISeriesPrimitive<Time> {
  private series: ISeriesApi<SeriesType, Time> | null = null;
  private requestUpdateFn: (() => void) | null = null;
  private labels: readonly ChartPositionLabel[] = [];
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

  setLabels(labels: readonly ChartPositionLabel[]): void {
    this.labels = labels;
    this.updateAllViews();
    this.requestUpdateFn?.();
  }

  updateAllViews(): void {
    this.view.update(this.labels, this.series);
  }

  paneViews(): readonly IPrimitivePaneView[] {
    return this.views;
  }
}
