package io.github.teldeck.android;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.net.ConnectivityManager;
import android.net.LinkProperties;
import android.net.Network;
import android.os.Build;
import android.os.Environment;
import android.os.IBinder;
import java.io.File;
import java.net.InetAddress;
import java.net.HttpURLConnection;
import java.net.ServerSocket;
import java.net.URL;
import java.util.ArrayList;
import java.util.List;

public final class LocalEngineService extends Service {
    private static final String CHANNEL_ID = "teldeck_engine";
    private static Process engineProcess;
    private static int activePort = 18795;
    private static String lastStartError = "";

    public static synchronized int getActivePort() {
        return activePort;
    }

    public static synchronized String getBaseUrl() {
        return "http://127.0.0.1:" + activePort;
    }

    public static synchronized String getLastStartError() {
        return lastStartError;
    }

    public static synchronized boolean isEngineAlive() {
        return engineProcess != null && engineProcess.isAlive();
    }

    public static File defaultLocalDownloadDir(Context ctx) {
        File publicDl = new File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS), "Teldeck");
        try {
            if ((publicDl.exists() || publicDl.mkdirs()) && publicDl.canWrite()) {
                return publicDl;
            }
        } catch (Exception ignored) {}
        File appExt = ctx.getExternalFilesDir(Environment.DIRECTORY_DOWNLOADS);
        if (appExt != null) {
            File sub = new File(appExt, "Teldeck");
            //noinspection ResultOfMethodCallIgnored
            sub.mkdirs();
            return sub;
        }
        File internal = new File(ctx.getFilesDir(), "downloads");
        //noinspection ResultOfMethodCallIgnored
        internal.mkdirs();
        return internal;
    }

    public static synchronized void ensureStarted(Context ctx) {
        if (isEngineAlive() && pingHealth(activePort)) {
            return;
        }
        stopEngineProcess();
        try {
            String nativeDir = ctx.getApplicationInfo().nativeLibraryDir;
            File bin = new File(nativeDir, "libteldeck_engine.so");
            if (!bin.exists()) {
                lastStartError = "未找到内置本地引擎: " + bin.getAbsolutePath();
                return;
            }
            activePort = pickPort(18795);
            File dataDir = new File(ctx.getFilesDir(), "teldeck-data");
            //noinspection ResultOfMethodCallIgnored
            dataDir.mkdirs();

            Models.NodeStore store = new Models.NodeStore(ctx);
            String dlPath = store.getLocalSaveDir(defaultLocalDownloadDir(ctx).getAbsolutePath());
            File dlDir = new File(dlPath);
            if (!dlDir.exists()) {
                //noinspection ResultOfMethodCallIgnored
                dlDir.mkdirs();
            }
            if (!dlDir.canWrite()) {
                dlDir = defaultLocalDownloadDir(ctx);
                store.setLocalSaveDir(dlDir.getAbsolutePath());
            }

            List<String> cmd = new ArrayList<>();
            cmd.add(bin.getAbsolutePath());
            cmd.add("--listen");
            cmd.add("127.0.0.1:" + activePort);
            cmd.add("--data-dir");
            cmd.add(dataDir.getAbsolutePath());
            cmd.add("--download-dir");
            cmd.add(dlDir.getAbsolutePath());

            String dns = detectSystemDns(ctx);
            if (!dns.isEmpty()) {
                cmd.add("--dns-servers");
                cmd.add(dns);
            }

            ProcessBuilder pb = new ProcessBuilder(cmd);
            pb.directory(ctx.getFilesDir());
            pb.redirectErrorStream(true);
            engineProcess = pb.start();

            for (int i = 0; i < 25; i++) {
                if (!engineProcess.isAlive()) {
                    lastStartError = "本地引擎进程提前退出 (code=" + engineProcess.exitValue() + ")";
                    return;
                }
                if (pingHealth(activePort)) {
                    lastStartError = "";
                    try {
                        Intent svc = new Intent(ctx, LocalEngineService.class);
                        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                            ctx.startForegroundService(svc);
                        } else {
                            ctx.startService(svc);
                        }
                    } catch (Exception ignored) {}
                    return;
                }
                Thread.sleep(160);
            }
            lastStartError = "等待本地引擎健康检查超时";
        } catch (Exception e) {
            lastStartError = e.getMessage() == null ? e.toString() : e.getMessage();
        }
    }

    private static boolean pingHealth(int port) {
        HttpURLConnection conn = null;
        try {
            conn = (HttpURLConnection) new URL("http://127.0.0.1:" + port + "/api/health").openConnection();
            conn.setConnectTimeout(800);
            conn.setReadTimeout(800);
            return conn.getResponseCode() == 200;
        } catch (Exception e) {
            return false;
        } finally {
            if (conn != null) conn.disconnect();
        }
    }

    private static int pickPort(int preferred) {
        try (ServerSocket s = new ServerSocket(preferred)) {
            return s.getLocalPort();
        } catch (Exception ignored) {
            try (ServerSocket s2 = new ServerSocket(0)) {
                return s2.getLocalPort();
            } catch (Exception e) {
                return preferred;
            }
        }
    }

    private static String detectSystemDns(Context ctx) {
        List<String> list = new ArrayList<>();
        try {
            ConnectivityManager cm = (ConnectivityManager) ctx.getSystemService(Context.CONNECTIVITY_SERVICE);
            if (cm != null) {
                Network net = cm.getActiveNetwork();
                if (net != null) {
                    LinkProperties lp = cm.getLinkProperties(net);
                    if (lp != null) {
                        for (InetAddress addr : lp.getDnsServers()) {
                            String host = addr.getHostAddress();
                            if (host != null && !host.isEmpty()) {
                                list.add(host.contains(":") ? ("[" + host + "]:53") : (host + ":53"));
                            }
                        }
                    }
                }
            }
        } catch (Exception ignored) {}
        list.add("223.5.5.5:53");
        list.add("1.1.1.1:53");
        StringBuilder sb = new StringBuilder();
        for (int i = 0; i < list.size(); i++) {
            if (i > 0) sb.append(',');
            sb.append(list.get(i));
        }
        return sb.toString();
    }

    public static synchronized void stopEngineProcess() {
        if (engineProcess != null) {
            try {
                engineProcess.destroy();
            } catch (Exception ignored) {}
            engineProcess = null;
        }
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        createNotificationChannel();
        Intent openIntent = new Intent(this, MainActivity.class);
        PendingIntent pi = PendingIntent.getActivity(
            this, 0, openIntent,
            PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);

        Notification.Builder nb = Build.VERSION.SDK_INT >= Build.VERSION_CODES.O
            ? new Notification.Builder(this, CHANNEL_ID)
            : new Notification.Builder(this);
        Notification n = nb
            .setContentTitle("Teldeck 本地下载服务运行中")
            .setContentText("支持手机本地下载与远程控制飞牛 / Windows 节点")
            .setSmallIcon(android.R.drawable.stat_sys_download_done)
            .setContentIntent(pi)
            .setOngoing(true)
            .build();
        try {
            startForeground(101, n);
        } catch (Exception ignored) {}
        return START_STICKY;
    }

    private void createNotificationChannel() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            NotificationChannel ch = new NotificationChannel(
                CHANNEL_ID, "Teldeck 后台传输服务", NotificationManager.IMPORTANCE_LOW);
            NotificationManager nm = (NotificationManager) getSystemService(Context.NOTIFICATION_SERVICE);
            if (nm != null) nm.createNotificationChannel(ch);
        }
    }

    @Override
    public void onDestroy() {
        stopEngineProcess();
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }
}
