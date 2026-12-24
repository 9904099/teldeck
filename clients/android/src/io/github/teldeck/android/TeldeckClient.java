package io.github.teldeck.android;

import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import org.json.JSONArray;
import org.json.JSONObject;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URI;
import java.net.URL;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.security.cert.X509Certificate;
import java.util.ArrayList;
import java.util.List;
import javax.net.ssl.HttpsURLConnection;
import javax.net.ssl.SSLContext;
import javax.net.ssl.SSLSocketFactory;
import javax.net.ssl.TrustManager;
import javax.net.ssl.X509TrustManager;

public final class TeldeckClient {
    public final Models.NodeProfile profile;
    private static SSLSocketFactory trustAllFactory;

    public TeldeckClient(Models.NodeProfile profile) {
        this.profile = profile;
    }

    public static String normalizeBaseUrl(String raw) {
        String s = raw == null ? "" : raw.trim();
        if (!s.regionMatches(true, 0, "http://", 0, 7) && !s.regionMatches(true, 0, "https://", 0, 8)) {
            s = "http://" + s;
        }
        while (s.endsWith("/")) s = s.substring(0, s.length() - 1);
        return s;
    }

    private static synchronized SSLSocketFactory getTrustAllFactory() throws Exception {
        if (trustAllFactory == null) {
            TrustManager[] tms = new TrustManager[]{
                new X509TrustManager() {
                    @Override public void checkClientTrusted(X509Certificate[] c, String a) {}
                    @Override public void checkServerTrusted(X509Certificate[] c, String a) {}
                    @Override public X509Certificate[] getAcceptedIssuers() { return new X509Certificate[0]; }
                }
            };
            SSLContext sc = SSLContext.getInstance("TLS");
            sc.init(null, tms, new SecureRandom());
            trustAllFactory = sc.getSocketFactory();
        }
        return trustAllFactory;
    }

    public static Models.NodeProfile claimRemoteNode(String rawUrl, String code, String deviceName, boolean trustSelfSigned) throws Exception {
        String base = normalizeBaseUrl(rawUrl);
        Models.NodeProfile temp = new Models.NodeProfile();
        temp.id = "claiming";
        temp.baseUrl = base;
        temp.trustSelfSigned = trustSelfSigned;
        TeldeckClient cli = new TeldeckClient(temp);

        JSONObject req = new JSONObject();
        req.put("code", code.trim().toUpperCase());
        req.put("name", deviceName.trim());
        JSONObject res = new JSONObject(cli.request("POST", "/api/device-pairings/claim", req.toString()));

        Models.NodeProfile out = new Models.NodeProfile();
        out.id = java.util.UUID.randomUUID().toString();
        out.baseUrl = base;
        out.bearerToken = res.getString("token");
        out.accountId = res.optString("account_id", "");
        out.platform = res.optString("platform", "");
        String nodeName = res.optString("node_name", "");
        if (nodeName.isEmpty()) {
            try { nodeName = new URI(base).getHost(); } catch (Exception ignored) {}
        }
        out.name = (nodeName == null || nodeName.isEmpty()) ? "远程节点" : nodeName;
        out.trustSelfSigned = trustSelfSigned;
        return out;
    }

    public Models.WorkspaceSnapshot getSnapshot(String localAccountId) throws Exception {
        Models.WorkspaceSnapshot snap = new Models.WorkspaceSnapshot();
        if (!profile.isLocal()) {
            JSONObject o = new JSONObject(request("GET", "/api/remote/node", null));
            snap.nodeName = o.optString("node_name", profile.name);
            snap.version = o.optString("version", "");
            snap.platform = o.optString("platform", "");
            snap.fnos = o.optBoolean("fnos", false);
            snap.selectedDirectory = o.optString("selected_directory", "");
            JSONObject acc = o.optJSONObject("account");
            if (acc != null) {
                snap.accountId = acc.optString("account_id", "");
                snap.accountStatus = acc.optString("status", "");
                snap.accountDisplayName = acc.optString("display_name", "");
            }
            JSONObject ov = o.optJSONObject("overview");
            if (ov != null) {
                snap.totalSpeedBps = ov.optDouble("total_speed_bps", 0.0);
                snap.diskFreeBytes = ov.optLong("disk_free_bytes", 0L);
            }
            JSONObject ds = o.optJSONObject("download_settings");
            if (ds != null) {
                snap.maxConcurrent = ds.optInt("max_concurrent", 2);
                snap.parallel = ds.optInt("parallel_chunks", ds.optInt("parallel", 4));
                snap.globalSpeedLimit = ds.optLong("speed_limit", ds.optLong("global_speed_limit", 0L));
            }
            return snap;
        }

        JSONObject health = new JSONObject(request("GET", "/api/health", null));
        snap.nodeName = "手机本机";
        snap.version = health.optString("version", "");
        snap.platform = "android";
        try {
            JSONObject dirs = new JSONObject(request("GET", "/api/download-directories?mode=roots", null));
            String root = dirs.optString("root", "");
            String sel = dirs.optString("selected", "");
            snap.selectedDirectory = sel.isEmpty() ? root : (root + "/" + sel);
        } catch (Exception ignored) {}
        try {
            JSONObject ov = new JSONObject(request("GET", "/api/downloads/overview", null));
            snap.totalSpeedBps = ov.optDouble("total_speed_bps", 0.0);
            snap.diskFreeBytes = ov.optLong("disk_free_bytes", 0L);
        } catch (Exception ignored) {}
        try {
            JSONObject ds = new JSONObject(request("GET", "/api/settings/download", null));
            snap.maxConcurrent = ds.optInt("max_concurrent", 2);
            snap.parallel = ds.optInt("parallel_chunks", ds.optInt("parallel", 4));
            snap.globalSpeedLimit = ds.optLong("speed_limit", ds.optLong("global_speed_limit", 0L));
        } catch (Exception ignored) {}
        if (localAccountId != null && !localAccountId.isEmpty()) {
            try {
                JSONObject acc = new JSONObject(request("GET", "/api/accounts/" + enc(localAccountId) + "/status", null));
                snap.accountId = acc.optString("account_id", localAccountId);
                snap.accountStatus = acc.optString("status", "");
                snap.accountDisplayName = acc.optString("display_name", "");
            } catch (Exception ignored) {}
        }
        return snap;
    }

    public List<Models.TaskItem> getDownloads() throws Exception {
        String path = profile.isLocal() ? "/api/downloads" : "/api/remote/downloads";
        JSONArray arr = new JSONArray(request("GET", path, null));
        List<Models.TaskItem> list = new ArrayList<>(arr.length());
        for (int i = 0; i < arr.length(); i++) {
            JSONObject o = arr.getJSONObject(i);
            Models.TaskItem t = new Models.TaskItem();
            t.id = o.optString("id", "");
            t.chatId = o.optLong("chat_id", 0L);
            t.messageId = o.optLong("message_id", 0L);
            t.fileName = o.optString("file_name", "");
            t.targetPath = o.optString("target_path", "");
            t.expectedSize = o.optLong("expected_size", 0L);
            t.downloadedBytes = o.optLong("downloaded_bytes", 0L);
            t.status = o.optString("status", "");
            t.speedBps = o.optDouble("speed_bps", 0.0);
            t.etaSeconds = o.optLong("eta_seconds", 0L);
            t.lastError = o.optString("last_error", "");
            list.add(t);
        }
        return list;
    }

    public void batchAction(List<String> ids, String action, Boolean deleteFiles) throws Exception {
        if (ids == null || ids.isEmpty()) return;
        String path = profile.isLocal() ? "/api/downloads/actions" : "/api/remote/downloads/actions";
        String act = (!profile.isLocal() && "cancel".equals(action)) ? "stop" : action;
        JSONObject req = new JSONObject();
        JSONArray idArr = new JSONArray();
        for (String id : ids) idArr.put(id);
        req.put("ids", idArr);
        req.put("action", act);
        if (deleteFiles != null) req.put("delete_files", deleteFiles.booleanValue());
        request("POST", path, req.toString());
    }

    public void singleAction(String taskId, String action) throws Exception {
        if (profile.isLocal() && ("pause".equals(action) || "resume".equals(action) || "retry".equals(action) || "cancel".equals(action))) {
            JSONObject req = new JSONObject();
            req.put("action", action);
            request("POST", "/api/downloads/" + enc(taskId) + "/action", req.toString());
            return;
        }
        String mapped = ("resume".equals(action) || "retry".equals(action)) ? "start" : ("cancel".equals(action) ? "stop" : action);
        List<String> one = new ArrayList<>(1);
        one.add(taskId);
        batchAction(one, mapped, null);
    }

    public List<Models.ChatItem> getChats(String localAccountId, String query) throws Exception {
        String q = (query == null || query.trim().isEmpty()) ? "" : ("?q=" + enc(query.trim()));
        String path;
        if (!profile.isLocal()) {
            path = "/api/remote/chats" + q;
        } else {
            if (localAccountId == null || localAccountId.isEmpty()) return new ArrayList<>();
            path = "/api/accounts/" + enc(localAccountId) + "/chats" + q;
        }
        JSONArray arr = new JSONArray(request("GET", path, null));
        List<Models.ChatItem> out = new ArrayList<>(arr.length());
        for (int i = 0; i < arr.length(); i++) {
            JSONObject o = arr.getJSONObject(i);
            Models.ChatItem c = new Models.ChatItem();
            c.id = o.optLong("id", 0L);
            c.kind = o.optString("kind", "");
            c.title = o.optString("title", "会话 #" + c.id);
            c.username = o.optString("username", "");
            out.add(c);
        }
        return out;
    }

    public void syncChats(String localAccountId) throws Exception {
        if (!profile.isLocal()) {
            request("POST", "/api/remote/chats/sync", "{}");
            return;
        }
        if (localAccountId == null || localAccountId.isEmpty()) throw new Exception("请先登录本机 Telegram 账号");
        request("POST", "/api/accounts/" + enc(localAccountId) + "/chats/sync", "{}");
    }

    public void triggerChatMediaSync(String localAccountId, long chatId) {
        try {
            String path = profile.isLocal()
                ? ("/api/accounts/" + enc(localAccountId) + "/chats/" + chatId + "/media/sync")
                : ("/api/remote/chats/" + chatId + "/media/sync");
            request("POST", path, "{}");
        } catch (Exception ignored) {}
    }

    public List<Models.MessageItem> getMessages(String localAccountId, long chatId) throws Exception {
        return getMessages(localAccountId, chatId, false, false, "");
    }

    public List<Models.MessageItem> getMessages(String localAccountId, long chatId, boolean mediaOnly, boolean hideDownloaded, String query) throws Exception {
        StringBuilder qs = new StringBuilder("?limit=80");
        if (mediaOnly) qs.append("&media_only=true");
        if (hideDownloaded) qs.append("&downloaded=false");
        if (query != null && !query.trim().isEmpty()) qs.append("&q=").append(enc(query.trim()));
        String path = profile.isLocal()
            ? ("/api/accounts/" + enc(localAccountId) + "/chats/" + chatId + "/messages" + qs)
            : ("/api/remote/chats/" + chatId + "/messages" + qs);
        JSONObject page = new JSONObject(request("GET", path, null));
        JSONArray arr = page.optJSONArray("items");
        List<Models.MessageItem> out = new ArrayList<>();
        if (arr == null) return out;
        for (int i = 0; i < arr.length(); i++) {
            JSONObject o = arr.getJSONObject(i);
            Models.MessageItem m = new Models.MessageItem();
            m.id = o.optLong("id", 0L);
            m.chatId = o.optLong("chat_id", chatId);
            m.sender = o.optString("sender_name", o.optString("sender", ""));
            m.text = o.optString("text", "");
            m.date = o.optString("date", "");
            JSONObject media = o.optJSONObject("media");
            if (media != null) {
                m.hasMedia = true;
                m.mediaName = media.optString("file_name", "message-" + m.id + ".bin");
                m.mediaType = media.optString("media_type", "");
                m.mediaSize = media.optLong("size", 0L);
                m.mediaDownloaded = media.optBoolean("downloaded", false);
            }
            out.add(m);
        }
        return out;
    }

    public List<Models.MediaItem> getMedia(String localAccountId, long chatId, String query, String typeFilter, int offset, int limit, int[] outTotal) throws Exception {
        List<Long> one = new ArrayList<>(1);
        one.add(chatId);
        return getMediaMulti(localAccountId, one, query, typeFilter, "", offset, limit, outTotal);
    }

    public List<Models.MediaItem> getMediaMulti(
            String localAccountId,
            List<Long> chatIds,
            String query,
            String typeFilter,
            String downloadedFilter,
            int offset,
            int limit,
            int[] outTotal) throws Exception {
        StringBuilder qs = new StringBuilder("?offset=").append(offset).append("&limit=").append(limit);
        boolean singleChat = (chatIds != null && chatIds.size() == 1);
        long fallbackChatId = singleChat ? chatIds.get(0) : 0L;
        if (!singleChat && chatIds != null && chatIds.size() > 1) {
            StringBuilder cs = new StringBuilder();
            for (int i = 0; i < chatIds.size(); i++) {
                if (i > 0) cs.append(",");
                cs.append(chatIds.get(i));
            }
            qs.append("&chats=").append(cs);
        }
        if (query != null && !query.trim().isEmpty()) qs.append("&q=").append(enc(query.trim()));
        if (typeFilter != null && !typeFilter.isEmpty() && !"all".equals(typeFilter)) qs.append("&type=").append(enc(typeFilter));
        if ("true".equals(downloadedFilter) || "false".equals(downloadedFilter)) qs.append("&downloaded=").append(downloadedFilter);
        String path;
        if (singleChat) {
            path = profile.isLocal()
                ? ("/api/accounts/" + enc(localAccountId) + "/chats/" + fallbackChatId + "/media" + qs)
                : ("/api/remote/chats/" + fallbackChatId + "/media" + qs);
        } else {
            path = profile.isLocal()
                ? ("/api/accounts/" + enc(localAccountId) + "/media" + qs)
                : ("/api/remote/media" + qs);
        }
        JSONObject page = new JSONObject(request("GET", path, null));
        if (outTotal != null && outTotal.length > 0) outTotal[0] = page.optInt("total", 0);
        JSONArray arr = page.optJSONArray("items");
        List<Models.MediaItem> out = new ArrayList<>();
        if (arr == null) return out;
        for (int i = 0; i < arr.length(); i++) {
            JSONObject o = arr.getJSONObject(i);
            Models.MediaItem m = new Models.MediaItem();
            m.chatId = o.optLong("chat_id", fallbackChatId);
            m.chatTitle = o.optString("chat_title", "");
            m.messageId = o.optLong("message_id", 0L);
            m.fileName = o.optString("file_name", "");
            m.mediaType = o.optString("media_type", "");
            m.size = o.optLong("size", 0L);
            m.date = o.optString("date", "");
            m.downloaded = o.optBoolean("downloaded", false);
            out.add(m);
        }
        return out;
    }

    public List<Models.DirEntry> getDirectoryChildren(String localRoot, String relPath) throws Exception {
        String path = profile.isLocal()
            ? ("/api/download-directories/children?root=" + enc(localRoot) + "&path=" + enc(relPath))
            : ("/api/remote/download-directories/children?path=" + enc(relPath));
        JSONObject res = new JSONObject(request("GET", path, null));
        JSONArray arr = res.optJSONArray("items");
        List<Models.DirEntry> out = new ArrayList<>();
        if (arr == null) return out;
        for (int i = 0; i < arr.length(); i++) {
            JSONObject o = arr.getJSONObject(i);
            Models.DirEntry d = new Models.DirEntry();
            d.name = o.optString("name", "");
            d.path = o.optString("path", "");
            d.hasChildren = o.optBoolean("has_children", false);
            d.writable = o.optBoolean("writable", true);
            out.add(d);
        }
        return out;
    }

    public void createSubdirectory(String localRoot, String relPath) throws Exception {
        JSONObject req = new JSONObject();
        if (profile.isLocal()) req.put("root", localRoot);
        req.put("path", relPath);
        request("POST", profile.isLocal() ? "/api/download-directories" : "/api/remote/download-directories", req.toString());
    }

    public void selectArbitraryLocalDirectory(String fullPath) throws Exception {
        JSONObject req = new JSONObject();
        req.put("path", fullPath);
        req.put("select", true);
        req.put("create", true);
        request("POST", "/api/download-directories/roots", req.toString());
    }

    public void selectRemoteSubdirectory(String relPath) throws Exception {
        JSONObject req = new JSONObject();
        req.put("path", relPath == null ? "" : relPath);
        request("PUT", "/api/remote/download-directories/selection", req.toString());
    }

    public int enqueueDownloads(
            String localAccountId,
            long chatId,
            List<Models.MediaItem> items,
            String targetFolder,
            boolean saveDefault,
            String customFileName,
            boolean flat,
            boolean prioritize) throws Exception {
        if (items == null || items.isEmpty()) return 0;
        if (profile.isLocal()) {
            if (localAccountId == null || localAccountId.isEmpty()) throw new Exception("请先登录手机本机 Telegram 账号");
            if (targetFolder != null && !targetFolder.trim().isEmpty()) {
                JSONObject rReq = new JSONObject();
                rReq.put("path", targetFolder.trim());
                rReq.put("select", saveDefault);
                rReq.put("create", true);
                request("POST", "/api/download-directories/roots", rReq.toString());
            }
            long singleChatId = 0L;
            boolean multiChat = false;
            for (Models.MediaItem m : items) {
                long cid = m.chatId != 0L ? m.chatId : chatId;
                if (singleChatId == 0L) singleChatId = cid;
                else if (singleChatId != cid) multiChat = true;
            }
            if (singleChatId == 0L) multiChat = true;

            JSONObject req = new JSONObject();
            if (multiChat) {
                JSONArray refs = new JSONArray();
                for (Models.MediaItem m : items) {
                    JSONObject ref = new JSONObject();
                    ref.put("chat_id", m.chatId != 0L ? m.chatId : chatId);
                    ref.put("message_id", m.messageId);
                    refs.put(ref);
                }
                req.put("items", refs);
            } else {
                JSONArray mids = new JSONArray();
                for (Models.MediaItem m : items) mids.put(m.messageId);
                req.put("message_ids", mids);
            }
            if (targetFolder != null && !targetFolder.trim().isEmpty()) {
                req.put("root", targetFolder.trim());
                req.put("directory", "");
            }
            req.put("save_as_default", saveDefault);
            req.put("flat", flat);
            req.put("prioritize", prioritize);
            if (items.size() == 1 && customFileName != null && !customFileName.trim().isEmpty()) {
                req.put("file_name", customFileName.trim());
            }
            String endpoint = multiChat
                ? ("/api/accounts/" + enc(localAccountId) + "/downloads")
                : ("/api/accounts/" + enc(localAccountId) + "/chats/" + singleChatId + "/downloads");
            JSONObject res = new JSONObject(request("POST", endpoint, req.toString()));
            return res.optInt("created", items.size());
        } else {
            if (saveDefault && targetFolder != null) {
                selectRemoteSubdirectory(targetFolder.trim());
            }
            JSONObject req = new JSONObject();
            JSONArray arr = new JSONArray();
            long ts = System.currentTimeMillis();
            for (Models.MediaItem m : items) {
                long cid = m.chatId != 0L ? m.chatId : chatId;
                JSONObject it = new JSONObject();
                it.put("chat_id", cid);
                it.put("message_id", m.messageId);
                it.put("file_name", m.displayName());
                it.put("expected_size", m.size);
                it.put("idempotency_key", cid + "-" + m.messageId + "-" + ts);
                arr.put(it);
            }
            req.put("items", arr);
            if (targetFolder != null) req.put("directory", targetFolder.trim());
            req.put("flat", flat);
            req.put("prioritize", prioritize);
            if (items.size() == 1 && customFileName != null && !customFileName.trim().isEmpty()) {
                req.put("file_name", customFileName.trim());
            }
            JSONObject res = new JSONObject(request("POST", "/api/remote/downloads", req.toString()));
            return res.optInt("created", items.size());
        }
    }

    public void saveDownloadSettings(int maxConcurrent, int parallel, long speedLimitBps) throws Exception {
        JSONObject req = new JSONObject();
        req.put("max_concurrent", maxConcurrent);
        req.put("parallel_chunks", parallel);
        req.put("speed_limit", speedLimitBps);
        request("PUT", profile.isLocal() ? "/api/settings/download" : "/api/remote/settings/download", req.toString());
    }

    // ---- Local-Only Telegram Login & Proxy ----
    public List<String> getLocalAccountIds() throws Exception {
        JSONArray arr = new JSONArray(request("GET", "/api/accounts", null));
        List<String> out = new ArrayList<>();
        for (int i = 0; i < arr.length(); i++) {
            out.add(arr.getJSONObject(i).optString("id", ""));
        }
        return out;
    }

    public void saveLocalAccount(String id, String label, int apiId, String apiHash) throws Exception {
        JSONObject req = new JSONObject();
        req.put("id", id);
        req.put("label", label);
        req.put("api_id", apiId);
        req.put("api_hash", apiHash);
        request("POST", "/api/accounts", req.toString());
    }

    public Bitmap startAndFetchLocalQr(String id) throws Exception {
        request("POST", "/api/accounts/" + enc(id) + "/qr", null);
        for (int i = 0; i < 20; i++) {
            Thread.sleep(500);
            JSONObject st = new JSONObject(request("GET", "/api/accounts/" + enc(id) + "/status", null));
            String err = st.optString("error", "");
            String qrUrl = st.optString("qr_url", "");
            if (!qrUrl.isEmpty()) {
                byte[] bytes = requestBytes("/api/accounts/" + enc(id) + "/qr.png");
                return BitmapFactory.decodeByteArray(bytes, 0, bytes.length);
            }
            if (!err.isEmpty()) {
                throw new Exception(err);
            }
        }
        throw new Exception("获取登录二维码超时，请检查代理连通性");
    }

    public String getLocalAccountStatus(String id) throws Exception {
        JSONObject st = new JSONObject(request("GET", "/api/accounts/" + enc(id) + "/status", null));
        return st.optString("status", "");
    }

    public String getLocalAccountDisplayName(String id) throws Exception {
        JSONObject st = new JSONObject(request("GET", "/api/accounts/" + enc(id) + "/status", null));
        String name = st.optString("display_name", "");
        String user = st.optString("username", "");
        if (!name.isEmpty() && !user.isEmpty()) return name + " (@" + user + ")";
        if (!name.isEmpty()) return name;
        if (!user.isEmpty()) return "@" + user;
        return st.optString("account_id", id);
    }

    public void syncLocalChats(String id) {
        try { request("POST", "/api/accounts/" + enc(id) + "/chats/sync", null); } catch (Exception ignored) {}
    }

    public void logoutLocalAccount(String id) throws Exception {
        request("DELETE", "/api/accounts/" + enc(id) + "/session", null);
    }

    public void startLocalPhone(String id, String phone) throws Exception {
        JSONObject req = new JSONObject();
        req.put("phone", phone);
        request("POST", "/api/accounts/" + enc(id) + "/phone", req.toString());
    }

    public String submitLocalCode(String id, String code) throws Exception {
        JSONObject req = new JSONObject();
        req.put("code", code);
        JSONObject res = new JSONObject(request("POST", "/api/accounts/" + enc(id) + "/code", req.toString()));
        return res.optString("status", "");
    }

    public void submitLocalPassword(String id, String password) throws Exception {
        JSONObject req = new JSONObject();
        req.put("password", password);
        request("POST", "/api/accounts/" + enc(id) + "/password", req.toString());
    }

    public List<Models.ProxyItem> getLocalProxies() throws Exception {
        JSONObject o = new JSONObject(request("GET", "/api/proxies", null));
        JSONArray arr = o.optJSONArray("items");
        List<Models.ProxyItem> out = new ArrayList<>();
        if (arr == null) return out;
        for (int i = 0; i < arr.length(); i++) {
            JSONObject p = arr.getJSONObject(i);
            Models.ProxyItem it = new Models.ProxyItem();
            it.id = p.optString("id", "");
            it.label = p.optString("label", "");
            it.address = p.optString("address", "");
            it.status = p.optString("state", "");
            it.enabled = p.optBoolean("active", false);
            JSONObject probe = p.optJSONObject("probe");
            if (probe != null) it.latencyMs = probe.optLong("latency_ms", 0L);
            out.add(it);
        }
        return out;
    }

    public Models.ProxyItem addLocalProxy(String label, String proxyUrl) throws Exception {
        JSONObject req = new JSONObject();
        req.put("label", label);
        req.put("proxy_url", proxyUrl);
        JSONObject p = new JSONObject(request("POST", "/api/proxies", req.toString()));
        Models.ProxyItem it = new Models.ProxyItem();
        it.id = p.optString("id", "");
        it.label = p.optString("label", "");
        it.address = p.optString("address", "");
        return it;
    }

    public void connectLocalProxy(String id) throws Exception {
        request("POST", "/api/proxies/" + enc(id) + "/connect", null);
    }

    public void disconnectLocalProxy() throws Exception {
        request("POST", "/api/proxies/direct", null);
    }

    private static String enc(String s) {
        try {
            return URLEncoder.encode(s == null ? "" : s, "UTF-8");
        } catch (Exception e) {
            return "";
        }
    }

    private HttpURLConnection open(String method, String path) throws Exception {
        URL url = new URL(normalizeBaseUrl(profile.baseUrl) + path);
        HttpURLConnection conn = (HttpURLConnection) url.openConnection();
        if (conn instanceof HttpsURLConnection && profile.trustSelfSigned) {
            HttpsURLConnection https = (HttpsURLConnection) conn;
            https.setSSLSocketFactory(getTrustAllFactory());
            https.setHostnameVerifier((hostname, session) -> true);
        }
        conn.setRequestMethod(method);
        conn.setConnectTimeout(8000);
        conn.setReadTimeout(20000);
        if (!profile.isLocal() && profile.bearerToken != null && !profile.bearerToken.isEmpty()) {
            conn.setRequestProperty("Authorization", "Bearer " + profile.bearerToken);
        }
        return conn;
    }

    private String request(String method, String path, String jsonBody) throws Exception {
        HttpURLConnection conn = open(method, path);
        try {
            if (jsonBody != null) {
                conn.setDoOutput(true);
                conn.setRequestProperty("Content-Type", "application/json; charset=utf-8");
                byte[] bytes = jsonBody.getBytes(StandardCharsets.UTF_8);
                try (OutputStream os = conn.getOutputStream()) {
                    os.write(bytes);
                }
            }
            int code = conn.getResponseCode();
            InputStream is = (code >= 200 && code < 300) ? conn.getInputStream() : conn.getErrorStream();
            String resp = is == null ? "" : new String(readAll(is), StandardCharsets.UTF_8);
            if (code < 200 || code >= 300) {
                String msg = resp;
                try {
                    JSONObject errObj = new JSONObject(resp);
                    if (errObj.has("error")) msg = errObj.getString("error");
                } catch (Exception ignored) {}
                throw new Exception((msg == null || msg.isEmpty()) ? ("HTTP " + code) : msg);
            }
            return resp;
        } finally {
            conn.disconnect();
        }
    }

    private byte[] requestBytes(String path) throws Exception {
        HttpURLConnection conn = open("GET", path);
        try {
            int code = conn.getResponseCode();
            if (code < 200 || code >= 300) throw new Exception("HTTP " + code);
            try (InputStream is = conn.getInputStream()) {
                return readAll(is);
            }
        } finally {
            conn.disconnect();
        }
    }

    private static byte[] readAll(InputStream is) throws Exception {
        ByteArrayOutputStream bos = new ByteArrayOutputStream();
        byte[] buf = new byte[8192];
        int n;
        while ((n = is.read(buf)) != -1) {
            bos.write(buf, 0, n);
        }
        return bos.toByteArray();
    }
}
