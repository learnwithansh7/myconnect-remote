package com.myconnect.remote.core;

import android.content.Context;
import android.net.ConnectivityManager;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.os.Handler;
import android.os.Looper;

import org.json.JSONObject;

import java.io.IOException;
import java.net.ConnectException;
import java.net.SocketTimeoutException;
import java.net.UnknownHostException;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;

import javax.net.ssl.SSLException;

import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.Response;
import okhttp3.ResponseBody;

public final class ApiClient {

    public interface HealthCallback {
        void onResult(HostHealth health);
    }

    private static final OkHttpClient HTTP = new OkHttpClient.Builder()
            .connectTimeout(6, TimeUnit.SECONDS)
            .readTimeout(8, TimeUnit.SECONDS)
            .writeTimeout(8, TimeUnit.SECONDS)
            .retryOnConnectionFailure(true)
            .build();

    private static final ExecutorService EXEC = Executors.newSingleThreadExecutor();
    private static final Handler MAIN = new Handler(Looper.getMainLooper());

    private ApiClient() {}

    public static String getNetworkLabel(Context ctx) {
        try {
            ConnectivityManager cm = (ConnectivityManager) ctx.getSystemService(Context.CONNECTIVITY_SERVICE);
            if (cm == null) return "Unknown";
            Network net = cm.getActiveNetwork();
            if (net == null) return "No Network";
            NetworkCapabilities caps = cm.getNetworkCapabilities(net);
            if (caps == null) return "No Network";
            if (caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)) return "Wi-Fi";
            if (caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR)) return "Mobile Data";
            if (caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET)) return "Ethernet";
            if (caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) return "VPN";
            return "Connected";
        } catch (Exception e) {
            return "Unknown";
        }
    }

    public static void checkHealth(Context ctx, String rawBaseUrl, HealthCallback callback) {
        final Context appCtx = ctx.getApplicationContext();
        final String baseUrl = AppPrefs.normalizeBaseUrl(rawBaseUrl);
        final String healthUrl = baseUrl + "/api/health";
        final String configUrl = baseUrl + "/api/public/config";

        DebugLog.info("HEALTH", "Checking " + healthUrl + " (net=" + getNetworkLabel(appCtx) + ")");

        EXEC.execute(() -> {
            HostHealth result = new HostHealth();
            result.checkedUrl = healthUrl;
            long start = System.nanoTime();

            Request req = new Request.Builder()
                    .url(healthUrl)
                    .header("Accept", "application/json")
                    .header("User-Agent", "MyConnectAndroid/2.1.0-p1")
                    .get()
                    .build();

            try (Response resp = HTTP.newCall(req).execute()) {
                result.latencyMs = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - start);
                result.httpCode = resp.code();
                ResponseBody body = resp.body();
                String text = body != null ? body.string() : "";
                result.rawHealthJson = text;

                if (!resp.isSuccessful()) {
                    result.ok = false;
                    result.errorMessage = "HTTP " + resp.code() + " — " + friendlyHttpError(resp.code());
                    DebugLog.warn("HEALTH", "Failed " + healthUrl + " -> " + result.errorMessage);
                    AppPrefs.recordHealthCheck(appCtx, baseUrl, false);
                    deliver(callback, result);
                    return;
                }

                JSONObject json = new JSONObject(text);
                result.ok = json.optBoolean("ok", false);
                result.version = json.optString("version", "unknown");
                result.mode = json.optString("mode", "host");
                result.capture = json.optString("capture", "unknown");
                result.encoder = json.optString("encoder", "unknown");
                result.ffmpegFound = json.optBoolean("ffmpeg_found", false);
                result.audioAvailable = json.optBoolean("audio_available", false);
                result.turnConfigured = json.optBoolean("turn_configured", false);
                result.googleOauthConfigured = json.optBoolean("google_oauth_configured", false);
                result.activeViewers = json.optInt("active_viewers", 0);
                result.uptimeSec = json.optLong("uptime_sec", 0L);

                if (!result.ok) {
                    result.errorMessage = "Host replied ok=false";
                    DebugLog.warn("HEALTH", "Host ok=false: " + text);
                } else {
                    DebugLog.info("HEALTH", "ONLINE " + result.latencyMs + "ms | v" + result.version
                            + " | " + result.capture + "/" + result.encoder
                            + " | audio=" + result.audioAvailable + " | uptime=" + result.formatUptime());
                    // Secondary check for public config (non-fatal if it fails)
                    fetchPublicConfig(configUrl, result);
                }
                AppPrefs.recordHealthCheck(appCtx, baseUrl, result.ok);
            } catch (Exception e) {
                result.latencyMs = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - start);
                result.ok = false;
                result.errorMessage = friendlyException(e);
                DebugLog.error("HEALTH", "Error reaching " + healthUrl + ": " + result.errorMessage, e);
                AppPrefs.recordHealthCheck(appCtx, baseUrl, false);
            }

            deliver(callback, result);
        });
    }

    private static void fetchPublicConfig(String configUrl, HostHealth result) {
        Request req = new Request.Builder()
                .url(configUrl)
                .header("Accept", "application/json")
                .header("User-Agent", "MyConnectAndroid/2.1.0-p1")
                .get()
                .build();
        try (Response resp = HTTP.newCall(req).execute()) {
            if (resp.isSuccessful() && resp.body() != null) {
                JSONObject json = new JSONObject(resp.body().string());
                result.allowPublicSignup = json.optBoolean("allow_public_signup", false);
                result.publicConfigLoaded = true;
                DebugLog.info("CONFIG", "Loaded public config (signup=" + result.allowPublicSignup + ")");
            } else {
                DebugLog.warn("CONFIG", "Public config returned HTTP " + resp.code());
            }
        } catch (IOException | org.json.JSONException e) {
            DebugLog.warn("CONFIG", "Public config error: " + e.getMessage());
        }
    }

    private static String friendlyHttpError(int code) {
        if (code == 404) return "Endpoint /api/health not found. Check server URL.";
        if (code == 502 || code == 503 || code == 504) return "Tailscale Funnel is up, but MyConnect host on PC is offline.";
        if (code == 401 || code == 403) return "Server denied request.";
        return "Unexpected server response.";
    }

    private static String friendlyException(Throwable e) {
        if (e instanceof UnknownHostException) {
            return "Cannot resolve host address. Check internet connection or Server URL.";
        }
        if (e instanceof SocketTimeoutException) {
            return "Connection timed out. PC may be asleep, offline, or blocked by firewall.";
        }
        if (e instanceof ConnectException) {
            return "Connection refused. Make sure MyConnectService is running on port 8765.";
        }
        if (e instanceof SSLException) {
            return "HTTPS/SSL error: " + e.getMessage();
        }
        if (e instanceof org.json.JSONException) {
            return "Server returned invalid JSON (not a MyConnect host).";
        }
        String m = e.getMessage();
        return (m != null && !m.isEmpty()) ? m : e.getClass().getSimpleName();
    }

    private static void deliver(HealthCallback cb, HostHealth health) {
        if (cb == null) return;
        MAIN.post(() -> cb.onResult(health));
    }
}
