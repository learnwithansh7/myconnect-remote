package com.myconnect.app;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Intent;
import android.content.SharedPreferences;
import android.graphics.Color;
import android.graphics.Typeface;
import android.media.projection.MediaProjectionManager;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.provider.Settings;
import android.text.InputType;
import android.view.Gravity;
import android.view.View;
import android.widget.ArrayAdapter;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.Spinner;
import android.widget.TextView;
import android.widget.Toast;

import org.bouncycastle.crypto.AsymmetricCipherKeyPair;
import org.bouncycastle.crypto.params.X25519PrivateKeyParameters;
import org.bouncycastle.crypto.params.X25519PublicKeyParameters;
import org.json.JSONArray;
import org.json.JSONObject;

import java.nio.charset.StandardCharsets;
import java.util.concurrent.TimeUnit;

import okhttp3.MediaType;
import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.RequestBody;
import okhttp3.Response;
import okhttp3.WebSocket;
import okhttp3.WebSocketListener;

public class MainActivity extends Activity {
    private static final MediaType JSON_TYPE = MediaType.parse("application/json; charset=utf-8");
    private static final int REQ_MEDIA_PROJECTION = 1001;

    private final OkHttpClient http = new OkHttpClient.Builder()
            .connectTimeout(5, TimeUnit.SECONDS)
            .readTimeout(10, TimeUnit.SECONDS)
            .build();
    private final Handler main = new Handler(Looper.getMainLooper());

    private CryptoProtocol.Identity identity;
    private SharedPreferences prefs;

    private TextView statusText;
    private TextView pairedCardText;
    private TextView confirmCodeText;
    private EditText remoteHostInput;
    private Button btnConnect;
    private Button btnShare;
    private Button btnAcc;
    private Button btnPing;
    private Button btnUnpair;
    private Spinner qualitySpinner;
    private EditText qrInput;
    private LinearLayout pairedSection;

    private boolean polling = false;

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        identity = CryptoProtocol.loadOrCreateIdentity(this);
        prefs = getSharedPreferences(CryptoProtocol.PREFS, MODE_PRIVATE);
        buildUi();
        refreshPairedState();
        handleIntent(getIntent());
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        handleIntent(intent);
    }

    private void handleIntent(Intent intent) {
        if (intent == null) return;
        Uri data = intent.getData();
        if (data != null && "myconnect".equals(data.getScheme())) {
            String payload = data.getFragment();
            if (payload == null || payload.isEmpty()) payload = data.getQueryParameter("data");
            if (payload != null && !payload.isEmpty()) {
                qrInput.setText(payload);
                startPairing(payload);
            }
        }
    }

    private int dp(int v) {
        return Math.round(v * getResources().getDisplayMetrics().density);
    }

    private void buildUi() {
        ScrollView scroll = new ScrollView(this);
        scroll.setBackgroundColor(Color.parseColor("#0B0F17"));

        LinearLayout root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        root.setPadding(dp(20), dp(24), dp(20), dp(24));
        scroll.addView(root);

        TextView title = new TextView(this);
        title.setText("MyConnect");
        title.setTextSize(26);
        title.setTypeface(null, Typeface.BOLD);
        title.setTextColor(Color.parseColor("#E8EEFC"));
        root.addView(title);

        TextView sub = new TextView(this);
        sub.setText("Phone ID: " + identity.deviceId + " · " + identity.deviceName);
        sub.setTextSize(12);
        sub.setTextColor(Color.parseColor("#93A4C3"));
        sub.setPadding(0, dp(4), 0, dp(16));
        root.addView(sub);

        // Paired PC card
        pairedSection = makeCard(root);
        TextView pTitle = label("Paired Computer", 16, "#DBE6FF", true);
        pairedSection.addView(pTitle);

        pairedCardText = label("", 13, "#93A4C3", false);
        pairedCardText.setPadding(0, dp(6), 0, dp(8));
        pairedSection.addView(pairedCardText);

        // Remote fallback host (Tailscale 100.x.y.z IP for connecting from ANY Wi-Fi / 4G / 5G!)
        TextView rLbl = label("Remote IP (Tailscale 100.x.y.z — works from any Wi-Fi/4G)", 11, "#93A4C3", false);
        pairedSection.addView(rLbl);
        LinearLayout rRow = new LinearLayout(this);
        rRow.setOrientation(LinearLayout.HORIZONTAL);
        LinearLayout.LayoutParams rRowLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        rRowLp.setMargins(0, dp(4), 0, dp(10));
        pairedSection.addView(rRow, rRowLp);

        remoteHostInput = new EditText(this);
        remoteHostInput.setHint("e.g. 100.x.y.z");
        remoteHostInput.setHintTextColor(Color.parseColor("#64748B"));
        remoteHostInput.setTextColor(Color.parseColor("#E8EEFC"));
        remoteHostInput.setTextSize(13);
        remoteHostInput.setSingleLine(true);
        remoteHostInput.setBackgroundColor(Color.parseColor("#080B12"));
        remoteHostInput.setPadding(dp(10), dp(8), dp(10), dp(8));
        rRow.addView(remoteHostInput, new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));

        Button btnSaveRemote = makeButton("Save", "#334155", "#FFFFFF");
        LinearLayout.LayoutParams srLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        srLp.leftMargin = dp(6);
        btnSaveRemote.setOnClickListener(v -> {
            String rip = remoteHostInput.getText().toString().trim();
            prefs.edit().putString("pc_remote_host", rip).apply();
            refreshPairedState();
            setStatus(rip.isEmpty() ? "Cleared remote IP (LAN only)." : "Saved remote fallback IP: " + rip);
        });
        rRow.addView(btnSaveRemote, srLp);

        TextView qLbl = label("Stream Quality (tuned for Realme C11)", 12, "#93A4C3", false);
        pairedSection.addView(qLbl);

        qualitySpinner = new Spinner(this);
        ArrayAdapter<String> adapter = new ArrayAdapter<>(
                this,
                android.R.layout.simple_spinner_dropdown_item,
                new String[]{"low (540p · 20 fps · best for 2.4 GHz)", "balanced (720p · 24 fps)", "sharp (900p · 30 fps)"}
        );
        qualitySpinner.setAdapter(adapter);
        qualitySpinner.setBackgroundColor(Color.parseColor("#1E293B"));
        qualitySpinner.setSelection(1);
        LinearLayout.LayoutParams spLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, dp(44));
        spLp.setMargins(0, dp(6), 0, dp(12));
        pairedSection.addView(qualitySpinner, spLp);

        btnConnect = makeButton("Access PC Screen", "#4F8CFF", "#FFFFFF");
        btnConnect.setOnClickListener(v -> openRemotePc());
        pairedSection.addView(btnConnect);

        // Phase 3: Phone -> PC Mirror & Accessibility Control
        btnShare = makeButton("Share Phone Screen to PC", "#7C3AED", "#FFFFFF");
        LinearLayout.LayoutParams shLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        shLp.topMargin = dp(8);
        btnShare.setOnClickListener(v -> togglePhoneShare());
        pairedSection.addView(btnShare, shLp);

        btnAcc = makeButton("Touch Control (Accessibility): OFF", "#1E293B", "#FDE68A");
        LinearLayout.LayoutParams accLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        accLp.topMargin = dp(8);
        btnAcc.setOnClickListener(v -> openAccessibilityPrompt());
        pairedSection.addView(btnAcc, accLp);

        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        LinearLayout.LayoutParams rowLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        rowLp.topMargin = dp(8);
        pairedSection.addView(row, rowLp);

        btnPing = makeButton("Encrypted Ping", "#1E293B", "#E8EEFC");
        LinearLayout.LayoutParams half1 = new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        half1.rightMargin = dp(4);
        btnPing.setOnClickListener(v -> sendEncryptedPing());
        row.addView(btnPing, half1);

        btnUnpair = makeButton("Unpair", "#3F1D23", "#FCA5A5");
        LinearLayout.LayoutParams half2 = new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        half2.leftMargin = dp(4);
        btnUnpair.setOnClickListener(v -> {
            prefs.edit().remove("pc_host").remove("pc_remote_host").remove("pc_port").remove("pc_id")
                    .remove("pc_name").remove("pc_token").remove("pc_aes_key").apply();
            refreshPairedState();
            setStatus("Unpaired PC.");
        });
        row.addView(btnUnpair, half2);

        // Pair card
        LinearLayout pairCard = makeCard(root);
        pairCard.addView(label("Pair With a PC", 16, "#DBE6FF", true));
        TextView hint = label("Paste the QR JSON or pairing link from your PC dashboard (or open via QR link).", 12, "#93A4C3", false);
        hint.setPadding(0, dp(6), 0, dp(10));
        pairCard.addView(hint);

        qrInput = new EditText(this);
        qrInput.setHint("Paste QR JSON / URL payload here");
        qrInput.setHintTextColor(Color.parseColor("#64748B"));
        qrInput.setTextColor(Color.parseColor("#E8EEFC"));
        qrInput.setTextSize(12);
        qrInput.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_MULTI_LINE);
        qrInput.setMinLines(2);
        qrInput.setMaxLines(4);
        qrInput.setBackgroundColor(Color.parseColor("#080B12"));
        qrInput.setPadding(dp(10), dp(10), dp(10), dp(10));
        pairCard.addView(qrInput);

        Button btnPair = makeButton("Start Encrypted Pairing", "#22C55E", "#052E16");
        LinearLayout.LayoutParams bpLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        bpLp.topMargin = dp(10);
        btnPair.setOnClickListener(v -> startPairing(qrInput.getText().toString().trim()));
        pairCard.addView(btnPair, bpLp);

        confirmCodeText = new TextView(this);
        confirmCodeText.setTextSize(32);
        confirmCodeText.setTypeface(null, Typeface.BOLD);
        confirmCodeText.setTextColor(Color.parseColor("#FDE68A"));
        confirmCodeText.setGravity(Gravity.CENTER);
        confirmCodeText.setLetterSpacing(0.25f);
        confirmCodeText.setVisibility(View.GONE);
        confirmCodeText.setPadding(0, dp(12), 0, dp(4));
        pairCard.addView(confirmCodeText);

        statusText = label("Ready.", 13, "#93C5FD", false);
        statusText.setBackgroundColor(Color.parseColor("#080B12"));
        statusText.setPadding(dp(12), dp(12), dp(12), dp(12));
        LinearLayout.LayoutParams stLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        stLp.topMargin = dp(12);
        root.addView(statusText, stLp);

        setContentView(scroll);
    }

    private LinearLayout makeCard(LinearLayout parent) {
        LinearLayout card = new LinearLayout(this);
        card.setOrientation(LinearLayout.VERTICAL);
        card.setBackgroundColor(Color.parseColor("#131A27"));
        card.setPadding(dp(16), dp(16), dp(16), dp(16));
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        lp.bottomMargin = dp(14);
        parent.addView(card, lp);
        return card;
    }

    private TextView label(String text, int sp, String hex, boolean bold) {
        TextView tv = new TextView(this);
        tv.setText(text);
        tv.setTextSize(sp);
        tv.setTextColor(Color.parseColor(hex));
        if (bold) tv.setTypeface(null, Typeface.BOLD);
        return tv;
    }

    private Button makeButton(String text, String bgHex, String fgHex) {
        Button b = new Button(this);
        b.setText(text);
        b.setAllCaps(false);
        b.setTextSize(14);
        b.setTypeface(null, Typeface.BOLD);
        b.setBackgroundColor(Color.parseColor(bgHex));
        b.setTextColor(Color.parseColor(fgHex));
        b.setPadding(dp(12), dp(12), dp(12), dp(12));
        return b;
    }

    private void setStatus(String msg) {
        main.post(() -> statusText.setText(msg));
    }

    private void refreshPairedState() {
        String pcHost = prefs.getString("pc_host", null);
        String pcRemote = prefs.getString("pc_remote_host", "");
        String pcName = prefs.getString("pc_name", null);
        int pcPort = prefs.getInt("pc_port", 8765);
        if (pcHost == null) {
            pairedSection.setVisibility(View.GONE);
        } else {
            pairedSection.setVisibility(View.VISIBLE);
            String extra = (pcRemote != null && !pcRemote.isEmpty()) ? "\nRemote: " + pcRemote + ":" + pcPort : "";
            pairedCardText.setText(pcName + "\nLAN: " + pcHost + ":" + pcPort + extra);
            if (remoteHostInput != null && remoteHostInput.getText().toString().isEmpty() && pcRemote != null) {
                remoteHostInput.setText(pcRemote);
            }
        }
        if (btnShare != null) {
            btnShare.setText(PhoneShareService.isRunning ? "Stop Sharing Phone Screen" : "Share Phone Screen to PC");
            btnShare.setBackgroundColor(Color.parseColor(PhoneShareService.isRunning ? "#B91C1C" : "#7C3AED"));
        }
        if (btnAcc != null) {
            boolean accOn = PhoneControlService.isEnabled();
            btnAcc.setText(accOn ? "Touch Control (Accessibility): ON" : "Enable Touch Control (Accessibility)");
            btnAcc.setTextColor(Color.parseColor(accOn ? "#86EFAC" : "#FDE68A"));
        }
    }

    @Override
    protected void onResume() {
        super.onResume();
        refreshPairedState();
    }

    private void togglePhoneShare() {
        if (PhoneShareService.isRunning) {
            Intent stop = new Intent(this, PhoneShareService.class).setAction(PhoneShareService.ACTION_STOP);
            startService(stop);
            setStatus("Stopped phone screen sharing.");
            main.postDelayed(this::refreshPairedState, 400);
            return;
        }
        MediaProjectionManager mpm = (MediaProjectionManager) getSystemService(MEDIA_PROJECTION_SERVICE);
        startActivityForResult(mpm.createScreenCaptureIntent(), REQ_MEDIA_PROJECTION);
    }

    private void openAccessibilityPrompt() {
        new AlertDialog.Builder(this)
                .setTitle("Enable Touch Control")
                .setMessage("To let your paired PC click, swipe, and press Back/Home/Recents during screen mirroring, enable 'MyConnect' in Android Accessibility Settings. MyConnect does NOT read your screen text.")
                .setPositiveButton("Open Settings", (d, w) ->
                        startActivity(new Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS)))
                .setNegativeButton("Cancel", null)
                .show();
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);
        if (requestCode == REQ_MEDIA_PROJECTION) {
            if (resultCode == RESULT_OK && data != null) {
                Intent svc = new Intent(this, PhoneShareService.class)
                        .setAction(PhoneShareService.ACTION_START)
                        .putExtra(PhoneShareService.EXTRA_RESULT_CODE, resultCode)
                        .putExtra(PhoneShareService.EXTRA_DATA, data);
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                    startForegroundService(svc);
                } else {
                    startService(svc);
                }
                setStatus("Sharing phone screen to PC! Open http://127.0.0.1:8765 on your PC.");
                main.postDelayed(this::refreshPairedState, 500);
            } else {
                setStatus("Screen capture permission denied.");
            }
        }
    }

    private String extractJsonPayload(String raw) throws Exception {
        if (raw.startsWith("{")) return raw;
        int hashIdx = raw.indexOf('#');
        if (hashIdx >= 0) {
            String frag = raw.substring(hashIdx + 1).trim();
            return new String(CryptoProtocol.b64d(frag), StandardCharsets.UTF_8);
        }
        return new String(CryptoProtocol.b64d(raw), StandardCharsets.UTF_8);
    }

    private void startPairing(String rawInput) {
        if (rawInput.isEmpty()) {
            setStatus("Please paste a QR payload or open via pairing link.");
            return;
        }
        polling = false;
        setStatus("Computing X25519 handshake...");
        new Thread(() -> {
            try {
                JSONObject qr = new JSONObject(extractJsonPayload(rawInput));
                JSONArray ips = qr.getJSONArray("ips");
                String host = ips.getString(0);
                int port = qr.getInt("port");
                String pairId = qr.getString("pairId");
                String secretB64 = qr.getString("secret");
                String desktopId = qr.getString("id");
                String desktopName = qr.optString("name", "Windows PC");
                byte[] desktopXPub = CryptoProtocol.b64d(qr.getString("x25519"));
                byte[] pairSecret = CryptoProtocol.b64d(secretB64);

                AsymmetricCipherKeyPair mobX = CryptoProtocol.generateEphemeralX25519();
                byte[] mobXPub = ((X25519PublicKeyParameters) mobX.getPublic()).getEncoded();
                byte[] shared = CryptoProtocol.x25519Exchange(
                        (X25519PrivateKeyParameters) mobX.getPrivate(), desktopXPub);
                CryptoProtocol.SessionMaterial mat = CryptoProtocol.deriveSessionKey(
                        shared, pairSecret, desktopId, identity.deviceId);

                JSONObject body = new JSONObject()
                        .put("pairId", pairId)
                        .put("secret", secretB64)
                        .put("deviceId", identity.deviceId)
                        .put("deviceName", identity.deviceName)
                        .put("x25519", CryptoProtocol.b64e(mobXPub))
                        .put("ed25519", CryptoProtocol.b64e(identity.ed25519Pub));

                Request req = new Request.Builder()
                        .url("http://" + host + ":" + port + "/api/pair/complete")
                        .post(RequestBody.create(body.toString(), JSON_TYPE))
                        .build();

                try (Response resp = http.newCall(req).execute()) {
                    String respStr = resp.body() != null ? resp.body().string() : "{}";
                    JSONObject jr = new JSONObject(respStr);
                    if (!resp.isSuccessful()) {
                        setStatus("Pairing rejected: " + jr.optString("detail", respStr));
                        return;
                    }
                    String serverCode = jr.getString("confirmCode");
                    if (!serverCode.equals(mat.confirmCode)) {
                        setStatus("SECURITY ERROR: 6-digit code mismatch!");
                        return;
                    }
                }

                main.post(() -> {
                    confirmCodeText.setVisibility(View.VISIBLE);
                    confirmCodeText.setText(mat.confirmCode);
                });
                setStatus("Check PC dashboard for code " + mat.confirmCode + " and click Approve & Trust...");

                String proof = CryptoProtocol.hmacProof(pairSecret, pairId);
                polling = true;
                long deadline = System.currentTimeMillis() + 120_000L;
                while (polling && System.currentTimeMillis() < deadline) {
                    Thread.sleep(1200);
                    Request sReq = new Request.Builder()
                            .url("http://" + host + ":" + port + "/api/pair/status/" + pairId + "?proof=" + proof)
                            .get()
                            .build();
                    try (Response sResp = http.newCall(sReq).execute()) {
                        if (!sResp.isSuccessful() || sResp.body() == null) continue;
                        JSONObject st = new JSONObject(sResp.body().string());
                        String state = st.optString("state", "");
                        if ("rejected".equals(state)) {
                            polling = false;
                            main.post(() -> confirmCodeText.setVisibility(View.GONE));
                            setStatus("Pairing was rejected on the PC.");
                            return;
                        }
                        if ("approved".equals(state) && st.has("encrypted_token")) {
                            String remoteHost = ips.length() > 1 ? ips.getString(1) : "";
                            JSONObject bundle = CryptoProtocol.decryptJson(mat.aesKey, st.getJSONObject("encrypted_token"));
                            prefs.edit()
                                    .putString("pc_host", host)
                                    .putString("pc_remote_host", remoteHost)
                                    .putInt("pc_port", port)
                                    .putString("pc_id", bundle.getString("desktop_id"))
                                    .putString("pc_name", bundle.optString("desktop_name", desktopName))
                                    .putString("pc_token", bundle.getString("session_token"))
                                    .putString("pc_aes_key", CryptoProtocol.b64e(mat.aesKey))
                                    .apply();
                            polling = false;
                            main.post(() -> {
                                confirmCodeText.setVisibility(View.GONE);
                                qrInput.setText("");
                                refreshPairedState();
                                Toast.makeText(this, "Paired with " + desktopName + "!", Toast.LENGTH_SHORT).show();
                            });
                            setStatus("Paired & encrypted trust saved! Tap 'Access PC Screen'.");
                            return;
                        }
                    }
                }
                if (polling) {
                    setStatus("Pairing timed out waiting for PC approval.");
                }
            } catch (Exception e) {
                setStatus("Pairing error: " + e.getMessage());
            }
        }).start();
    }

    private String selectedProfile() {
        int idx = qualitySpinner.getSelectedItemPosition();
        if (idx == 0) return "low";
        if (idx == 2) return "sharp";
        return "balanced";
    }

    private void openRemotePc() {
        if (prefs.getString("pc_host", null) == null) return;
        Intent intent = new Intent(this, RemotePcActivity.class);
        intent.putExtra("profile", selectedProfile());
        startActivity(intent);
    }

    private void sendEncryptedPing() {
        String lanHost = prefs.getString("pc_host", null);
        String remoteHost = prefs.getString("pc_remote_host", "");
        int port = prefs.getInt("pc_port", 8765);
        String token = prefs.getString("pc_token", null);
        String keyB64 = prefs.getString("pc_aes_key", null);
        if ((lanHost == null && (remoteHost == null || remoteHost.isEmpty())) || token == null || keyB64 == null) return;
        byte[] key = CryptoProtocol.b64d(keyB64);
        setStatus("Finding reachable PC (LAN or Remote)...");
        new Thread(() -> {
            String host = lanHost;
            try (java.net.Socket s = new java.net.Socket()) {
                s.connect(new java.net.InetSocketAddress(lanHost, port), 600);
            } catch (Exception e) {
                if (remoteHost != null && !remoteHost.isEmpty()) host = remoteHost;
            }
            final String chosen = host;
            long t0 = System.currentTimeMillis();
            String url = "ws://" + chosen + ":" + port + "/ws/device?device_id=" + identity.deviceId + "&token=" + token;
            Request req = new Request.Builder().url(url).build();
            http.newWebSocket(req, new WebSocketListener() {
                @Override
                public void onMessage(WebSocket ws, String text) {
                    try {
                        JSONObject msg = CryptoProtocol.decryptJson(key, new JSONObject(text));
                        String type = msg.optString("type");
                        if ("HELLO".equals(type)) {
                            JSONObject ping = new JSONObject().put("type", "PING").put("echo", "rmx3231");
                            ws.send(CryptoProtocol.encryptJson(key, ping).toString());
                        } else if ("PONG".equals(type)) {
                            long rtt = System.currentTimeMillis() - t0;
                            String label = chosen.equals(remoteHost) ? "REMOTE" : "LAN";
                            setStatus("Encrypted PONG OK (" + label + " " + chosen + ") — " + rtt + " ms RTT!");
                            ws.close(1000, "done");
                        }
                    } catch (Exception e) {
                        setStatus("Crypto error: " + e.getMessage());
                        ws.close(1000, "err");
                    }
                }

                @Override
                public void onFailure(WebSocket ws, Throwable t, Response r) {
                    setStatus("Ping failed (" + chosen + "): " + t.getMessage());
                }
            });
        }).start();
    }

    @Override
    protected void onDestroy() {
        polling = false;
        super.onDestroy();
    }
}
