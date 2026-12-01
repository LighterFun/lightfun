import { API_BASE } from "./api";

export interface StreamEvent<T = Record<string, unknown>> {
  type: string;
  topic?: string;
  payload?: T;
  ts?: number;
}

type StreamListener = (event: StreamEvent) => void;

interface SubEntry {
  topics: string[];
  listener: StreamListener;
}

/**
 * Shared subscription-driven SSE multiplex manager.
 * Components register topic interests (e.g. "launches", "markets", "market:1", "wallet:0x...").
 * A single EventSource stays connected to `/api/stream?topics=...` and only reconnects when
 * the active union of requested topics changes — zero polling intervals anywhere.
 */
class TopicStreamManager {
  private subs = new Set<SubEntry>();
  private es: EventSource | null = null;
  private activeKey = "";
  private syncTimer: ReturnType<typeof setTimeout> | null = null;

  subscribe(topics: string[], listener: StreamListener): () => void {
    const normalized = Array.from(
      new Set(topics.map((t) => t.trim().toLowerCase()).filter(Boolean)),
    );
    const entry: SubEntry = { topics: normalized, listener };
    this.subs.add(entry);
    this.scheduleSync();

    return () => {
      this.subs.delete(entry);
      this.scheduleSync();
    };
  }

  private scheduleSync() {
    if (this.syncTimer !== null) return;
    this.syncTimer = setTimeout(() => {
      this.syncTimer = null;
      this.syncConnection();
    }, 20);
  }

  private syncConnection() {
    const topicSet = new Set<string>();
    for (const sub of this.subs) {
      for (const t of sub.topics) {
        topicSet.add(t);
      }
    }
    const sorted = Array.from(topicSet).sort();
    const nextKey = sorted.join(",");

    if (sorted.length === 0) {
      if (this.es) {
        this.es.close();
        this.es = null;
      }
      this.activeKey = "";
      return;
    }

    if (nextKey === this.activeKey && this.es) {
      return;
    }

    if (this.es) {
      this.es.close();
      this.es = null;
    }
    this.activeKey = nextKey;

    const url = `${API_BASE}/api/stream?topics=${encodeURIComponent(nextKey)}`;
    const es = new EventSource(url);
    es.onmessage = (msg) => {
      try {
        const ev = JSON.parse(msg.data) as StreamEvent;
        if (!ev?.type || ev.type === "CONNECTED") return;
        const evTopic = (ev.topic || "").toLowerCase();
        for (const sub of this.subs) {
          if (
            sub.topics.includes("*") ||
            (evTopic && sub.topics.includes(evTopic)) ||
            (!evTopic && sub.topics.includes("launches"))
          ) {
            sub.listener(ev);
          }
        }
      } catch {
        // Ignore SSE keepalive comments
      }
    };
    this.es = es;
  }
}

export const topicStream = new TopicStreamManager();
