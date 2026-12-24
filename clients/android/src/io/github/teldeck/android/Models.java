package io.github.teldeck.android;

import android.content.Context;
import android.content.SharedPreferences;
import org.json.JSONArray;
import org.json.JSONObject;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.UUID;

public final class Models {
    private Models() {}

    public static final class NodeProfile {
        public String id;
        public String name;
        public String baseUrl;
        public String bearerToken;
        public String accountId;
        public String platform;
        public boolean trustSelfSigned = true;

        public boolean isLocal() {
            return "local".equals(id);
        }

        public String badgeTitle() {
            if (isLocal()) return "📱 本机";
            if ("windows".equalsIgnoreCase(platform)) return "💻 " + name;
            return "🖥️ " + name;
        }
    }

    public static final class NodeStore {
        private static final String PREFS = "teldeck_nodes_v2";
        private final SharedPreferences sp;

        public NodeStore(Context ctx) {
            this.sp = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        }

        public String getActiveNodeId() {
            return sp.getString("active_node_id", "local");
        }

        public void setActiveNodeId(String id) {
            sp.edit().putString("active_node_id", id == null ? "local" : id).apply();
        }

        public String getLocalSaveDir(String fallback) {
            String v = sp.getString("local_save_dir", "");
            return (v == null || v.trim().isEmpty()) ? fallback : v;
        }

        public void setLocalSaveDir(String dir) {
            sp.edit().putString("local_save_dir", dir).apply();
        }

        public List<NodeProfile> loadRemoteNodes() {
            List<NodeProfile> list = new ArrayList<>();
            try {
                String raw = sp.getString("remote_nodes", "[]");
                JSONArray arr = new JSONArray(raw);
                for (int i = 0; i < arr.length(); i++) {
                    JSONObject o = arr.getJSONObject(i);
                    NodeProfile p = new NodeProfile();
                    p.id = o.optString("id", UUID.randomUUID().toString());
                    p.name = o.optString("name", "远程节点");
                    p.baseUrl = o.optString("base_url", "");
                    p.bearerToken = o.optString("token", "");
                    p.accountId = o.optString("account_id", "");
                    p.platform = o.optString("platform", "");
                    p.trustSelfSigned = o.optBoolean("trust_self_signed", true);
                    if (!p.baseUrl.isEmpty() && !p.bearerToken.isEmpty()) {
                        list.add(p);
                    }
                }
            } catch (Exception ignored) {}
            return list;
        }

        public void saveRemoteNodes(List<NodeProfile> nodes) {
            try {
                JSONArray arr = new JSONArray();
                for (NodeProfile p : nodes) {
                    if (p.isLocal()) continue;
                    JSONObject o = new JSONObject();
                    o.put("id", p.id);
                    o.put("name", p.name);
                    o.put("base_url", p.baseUrl);
                    o.put("token", p.bearerToken);
                    o.put("account_id", p.accountId == null ? "" : p.accountId);
                    o.put("platform", p.platform == null ? "" : p.platform);
                    o.put("trust_self_signed", p.trustSelfSigned);
                    arr.put(o);
                }
                sp.edit().putString("remote_nodes", arr.toString()).apply();
            } catch (Exception ignored) {}
        }
    }

    public static final class WorkspaceSnapshot {
        public String nodeName = "Teldeck";
        public String version = "";
        public String platform = "";
        public boolean fnos;
        public String selectedDirectory = "";
        public String accountId = "";
        public String accountStatus = "";
        public String accountDisplayName = "";
        public double totalSpeedBps;
        public long diskFreeBytes;
        public int maxConcurrent = 2;
        public int parallel = 4;
        public long globalSpeedLimit;
    }

    public static final class TaskItem {
        public String id = "";
        public long chatId;
        public long messageId;
        public String fileName = "";
        public String targetPath = "";
        public long expectedSize;
        public long downloadedBytes;
        public String status = "";
        public double speedBps;
        public long etaSeconds;
        public String lastError = "";

        public int progressPercent() {
            if ("completed".equals(status)) return 100;
            if (expectedSize <= 0) return 0;
            long pct = (downloadedBytes * 100L) / expectedSize;
            return (int) Math.max(0L, Math.min(100L, pct));
        }
    }

    public static final class ChatItem {
        public long id;
        public String kind = "";
        public String title = "";
        public String username = "";

        public String kindLabel() {
            if ("channel".equals(kind)) return "频道";
            if ("group".equals(kind)) return "群组";
            if ("user".equals(kind)) return "私聊";
            return "会话";
        }
    }

    public static final class MessageItem {
        public long id;
        public long chatId;
        public String sender = "";
        public String text = "";
        public String date = "";
        public boolean hasMedia;
        public String mediaName = "";
        public String mediaType = "";
        public long mediaSize;
        public boolean mediaDownloaded;
    }

    public static final class MediaItem {
        public long chatId;
        public String chatTitle = "";
        public long messageId;
        public String fileName = "";
        public String mediaType = "";
        public long size;
        public String date = "";
        public boolean downloaded;

        public String displayName() {
            return (fileName == null || fileName.isEmpty()) ? ("message-" + messageId + ".bin") : fileName;
        }

        public String uniqueKey() {
            return chatId + ":" + messageId;
        }
    }

    public static final class DirEntry {
        public String name = "";
        public String path = "";
        public boolean hasChildren;
        public boolean writable = true;
    }

    public static final class ProxyItem {
        public String id = "";
        public String label = "";
        public String address = "";
        public String status = "";
        public boolean enabled;
        public long latencyMs;
    }

    public static String fmtBytes(double b) {
        if (b <= 0) return "0 B";
        String[] u = {"B", "KiB", "MiB", "GiB", "TiB"};
        int i = 0;
        while (b >= 1024.0 && i < u.length - 1) {
            b /= 1024.0;
            i++;
        }
        return i == 0 ? String.format(Locale.US, "%.0f %s", b, u[i]) : String.format(Locale.US, "%.1f %s", b, u[i]);
    }

    public static String fmtSpeed(double bps) {
        return bps <= 0 ? "0 B/s" : (fmtBytes(bps) + "/s");
    }

    public static String statusLabel(String s) {
        if (s == null) return "";
        switch (s) {
            case "running": return "下载中";
            case "queued": return "排队中";
            case "paused": return "已暂停";
            case "completed": return "已完成";
            case "retry_wait": return "等待重试";
            case "network_wait": return "等待网络";
            case "failed": return "失败";
            case "canceled": return "已取消";
            case "blocked_source_changed": return "源文件变更";
            default: return s;
        }
    }
}
