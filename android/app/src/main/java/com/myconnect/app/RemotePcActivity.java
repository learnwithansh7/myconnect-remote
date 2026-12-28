package com.myconnect.app;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.app.AlertDialog;
import android.content.Context;
import android.content.SharedPreferences;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.Matrix;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.SurfaceTexture;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.media.MediaCodec;
import android.media.MediaFormat;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.Looper;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.ScaleGestureDetector;
import android.view.Surface;
import android.view.TextureView;
import android.view.View;
import android.view.WindowManager;
import android.widget.Button;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.GridLayout;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.InetAddress;
import java.nio.ByteBuffer;
import java.util.Arrays;
import java.util.Locale;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;

import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.Response;
import okhttp3.WebSocket;
import okhttp3.WebSocketListener;
import okio.ByteString;

/**
 * Ultra-smooth PC viewer featuring:
 * - Android 11 low-latency hardware MediaCodec H.264 decoding (ddagrab + QSV source)
 * - Encrypted UDP fast-path with sequence numbers + latest-position coalescing (zero jitter)
 * - Reused AES-256-GCM cipher on a dedicated input thread (zero UI GC pauses)
 * - Aspect-fit TextureView with pinch-to-zoom (1x-4x) & two-finger pan
 * - Right-side floating menu (≡) with circular Shortcuts button
 * - Full transparent draggable Virtual Mouse overlay (Arrow cursor, L/R click, Drag Lock, Scroll Wheel)
 */
public class RemotePcActivity extends Activity implements TextureView.SurfaceTextureListener {
    private final OkHttpClient http = new OkHttpClient.Builder()
            .connectTimeout(5, TimeUnit.SECONDS)
            .readTimeout(0, TimeUnit.SECONDS)
            .pingInterval(5, TimeUnit.SECONDS)
            .build();
    private final Handler main = new Handler(Looper.getMainLooper());
    private volatile boolean pcControlEnabled = true;
    private volatile boolean reconnecting = false;
    private final Runnable reconnectTask = this::ensureConnected;

    private FrameLayout root;
    private TextureView textureView;
    private Surface videoSurface;
    private TextView hudBadge;
    private ArrowCursorView arrowCursor;
    private View tapDot;
    private View menuScrim;
    private LinearLayout menuPanel;
    private LinearLayout shortcutsPanel;
    private LinearLayout virtualMouseBox;
    private TextView menuModeBtn;
    private TextView menuMouseBtn;
    private TextView menuSensBtn;
    private TextView mouseLeftBtn;
    private TextView mouseLockBadge;

    // Input transport (UDP fast-path for MOVE + TCP WebSocket for guaranteed events)
    private HandlerThread inputThread;
    private Handler inputHandler;
    private CryptoProtocol.FastEncryptor fastEnc;
    private DatagramSocket udpSocket;
    private InetAddress pcInetAddr;
    private volatile int udpPort = 8766;
    private volatile byte[] udpTag = null;
    private final AtomicInteger udpSeq = new AtomicInteger(1);

    // Latest-position coalescing slot (eliminates rubber-banding on 2.4 GHz Wi-Fi!)
    private final AtomicBoolean movePending = new AtomicBoolean(false);
    private volatile float pendingMoveX = 0.5f;
    private volatile float pendingMoveY = 0.5f;
    private final Runnable flushMoveTask = this::flushLatestMove;

    // UIBC 8-byte binary packet opcodes
    private static final byte UIBC_MOVE = 0x01;
    private static final byte UIBC_DOWN = 0x02;
    private static final byte UIBC_UP = 0x03;
    private static final byte UIBC_CLICK = 0x04;
    private static final byte UIBC_SCROLL_V = 0x05;

    private String pcHost;
    private String pcLanHost;
    private String pcRemoteHost;
    private int hostAttempt = 0;
    private int pcPort;
    private String deviceId;
    private String token;
    private byte[] aesKey;
    private String profile;

    private WebSocket streamWs;
    private WebSocket ctrlWs;

    private MediaCodec decoder;
    private final Object codecLock = new Object();
    private int videoWidth = 1280;
    private int videoHeight = 720;
    private String captureKind = "ddagrab";
    private byte[] sps;
    private byte[] pps;
    private final ByteArrayOutputStream annexBuffer = new ByteArrayOutputStream(65536);

    // Aspect-fit + Zoom/Pan transform state
    private float viewW = 1f;
    private float viewH = 1f;
    private float fitLeft = 0f;
    private float fitTop = 0f;
    private float fitWidth = 1f;
    private float fitHeight = 1f;
    private float zoom = 1f;
    private float panX = 0f;
    private float panY = 0f;
    private static final float MIN_ZOOM = 1f;
    private static final float MAX_ZOOM = 4f;
    private final Matrix drawMatrix = new Matrix();
    private final Matrix inverseMatrix = new Matrix();
    private ScaleGestureDetector scaleDetector;

    // Control state
    private boolean trackpadMode = false;
    private boolean virtualMouseVisible = false;
    private boolean dragLocked = false;
    private float mouseSensitivity = 1.0f;
    private int sensIdx = 1; // 0=Slow, 1=Normal, 2=Fast
    private float cursorX = 0.5f;
    private float cursorY = 0.5f;
    private float lastTouchX = 0f;
    private float lastTouchY = 0f;
    private float lastPanMidX = 0f;
    private float lastPanMidY = 0f;
    private float lastScrollY = 0f;
    private float scrollAccum = 0f;
    private float mouseDragRawX = 0f;
    private float mouseDragRawY = 0f;
    private float mouseStartX = 0f;
    private float mouseStartY = 0f;
    private long downTimeMs = 0;
    private float downX = 0f;
    private float downY = 0f;
    private boolean dragging = false;
    private boolean multiTouchActive = false;
    private long lastTapMs = 0;
    private float touchSlopPx = 24f;

    private final Runnable longPressTask = () -> {
        if (!trackpadMode && !dragging && !multiTouchActive) {
            sendInputClick("right", cursorX, cursorY, 1);
            dragging = true;
            main.post(() -> Toast.makeText(this, "Right-click", Toast.LENGTH_SHORT).show());
        }
    };

    private final Runnable hideTapDotTask = () -> {
        if (tapDot != null) tapDot.setVisibility(View.GONE);
    };

    // Stats
    private final AtomicInteger framesDecoded = new AtomicInteger(0);
    private final AtomicLong bytesReceived = new AtomicLong(0);
    private boolean running = true;

    private int dp(int v) {
        return Math.round(v * getResources().getDisplayMetrics().density);
    }

    private GradientDrawable roundBg(String hex, int radiusDp, String strokeHex, int strokeDp) {
        GradientDrawable gd = new GradientDrawable();
        gd.setColor(Color.parseColor(hex));
        gd.setCornerRadius(dp(radiusDp));
        if (strokeHex != null && strokeDp > 0) {
            gd.setStroke(dp(strokeDp), Color.parseColor(strokeHex));
        }
        return gd;
    }

    /** Crisp translucent arrow pointer rendered at zero latency on the phone screen. */
    private final class ArrowCursorView extends View {
        private final Paint fill = new Paint(Paint.ANTI_ALIAS_FLAG);
        private final Paint stroke = new Paint(Paint.ANTI_ALIAS_FLAG);
        private final Path arrow = new Path();

        ArrowCursorView(Context ctx) {
            super(ctx);
            fill.setColor(Color.argb(225, 255, 255, 255));
            fill.setStyle(Paint.Style.FILL);
            stroke.setColor(Color.argb(220, 15, 23, 42));
            stroke.setStyle(Paint.Style.STROKE);
            stroke.setStrokeWidth(dp(2));
            stroke.setStrokeJoin(Paint.Join.ROUND);

            float s = dp(24);
            arrow.moveTo(0f, 0f);
            arrow.lineTo(0f, s);
            arrow.lineTo(s * 0.28f, s * 0.72f);
            arrow.lineTo(s * 0.50f, s * 1.05f);
            arrow.lineTo(s * 0.68f, s * 0.96f);
            arrow.lineTo(s * 0.46f, s * 0.64f);
            arrow.lineTo(s * 0.80f, s * 0.60f);
            arrow.close();
        }

        @Override
        protected void onDraw(Canvas canvas) {
            canvas.save();
            canvas.translate(dp(2), dp(2));
            canvas.drawPath(arrow, fill);
            canvas.drawPath(arrow, stroke);
            canvas.restore();
        }
    }

    @SuppressLint("ClickableViewAccessibility")
    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        hideSystemUi();
        touchSlopPx = dp(12);

        SharedPreferences prefs = getSharedPreferences(CryptoProtocol.PREFS, MODE_PRIVATE);
        pcLanHost = prefs.getString("pc_host", null);
        pcRemoteHost = prefs.getString("pc_remote_host", "");
        pcHost = pcLanHost;
        pcPort = prefs.getInt("pc_port", 8765);
        token = prefs.getString("pc_token", null);
        String keyB64 = prefs.getString("pc_aes_key", null);
        deviceId = CryptoProtocol.loadOrCreateIdentity(this).deviceId;
        profile = getIntent().getStringExtra("profile");
        if (profile == null) profile = "balanced";

        if ((pcLanHost == null || pcLanHost.isEmpty()) && (pcRemoteHost == null || pcRemoteHost.isEmpty())) {
            Toast.makeText(this, "No paired PC found", Toast.LENGTH_SHORT).show();
            finish();
            return;
        }
        if (pcHost == null || pcHost.isEmpty()) pcHost = pcRemoteHost;
        if (token == null || keyB64 == null) {
            Toast.makeText(this, "No paired PC found", Toast.LENGTH_SHORT).show();
            finish();
            return;
        }
        aesKey = CryptoProtocol.b64d(keyB64);

        inputThread = new HandlerThread("mc-input");
        inputThread.start();
        inputHandler = new Handler(inputThread.getLooper());
        inputHandler.post(() -> {
            try {
                fastEnc = new CryptoProtocol.FastEncryptor(aesKey);
                udpSocket = new DatagramSocket();
                pcInetAddr = InetAddress.getByName(pcHost);
            } catch (Exception ignored) {
            }
        });

        scaleDetector = new ScaleGestureDetector(this, new ScaleGestureDetector.SimpleOnScaleGestureListener() {
            @Override
            public boolean onScale(ScaleGestureDetector d) {
                float prevZoom = zoom;
                zoom = Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, zoom * d.getScaleFactor()));
                if (zoom != prevZoom) {
                    float factor = zoom / prevZoom;
                    float fx = d.getFocusX();
                    float fy = d.getFocusY();
                    panX = (panX - fx) * factor + fx;
                    panY = (panY - fy) * factor + fy;
                    applyTransform();
                }
                return true;
            }
        });

        root = new FrameLayout(this);
        root.setBackgroundColor(Color.BLACK);

        // Aspect-fit, zoomable TextureView
        textureView = new TextureView(this);
        textureView.setSurfaceTextureListener(this);
        textureView.setOnTouchListener(this::onVideoTouch);
        textureView.addOnLayoutChangeListener((v, l, t, r, b, ol, ot, or, ob) -> {
            viewW = Math.max(1f, r - l);
            viewH = Math.max(1f, b - t);
            applyTransform();
        });
        root.addView(textureView, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));

        // Brief ripple dot for Direct Touch feedback
        tapDot = new View(this);
        tapDot.setBackground(roundBg("#5538BDF8", 12, "#EEFFFFFF", 2));
        tapDot.setVisibility(View.GONE);
        root.addView(tapDot, new FrameLayout.LayoutParams(dp(18), dp(18)));

        // Medium-size transparent arrow pointer (visible in Virtual Mouse & Trackpad modes)
        arrowCursor = new ArrowCursorView(this);
        arrowCursor.setVisibility(View.GONE);
        root.addView(arrowCursor, new FrameLayout.LayoutParams(dp(30), dp(34)));

        // Tiny HUD badge (top-left)
        hudBadge = new TextView(this);
        hudBadge.setText("Connecting...");
        hudBadge.setTextColor(Color.parseColor("#E2E8F0"));
        hudBadge.setTextSize(10);
        hudBadge.setBackground(roundBg("#990B0F17", 10, "#44FFFFFF", 1));
        hudBadge.setPadding(dp(8), dp(4), dp(8), dp(4));
        FrameLayout.LayoutParams hudLp = new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.WRAP_CONTENT, FrameLayout.LayoutParams.WRAP_CONTENT,
                Gravity.TOP | Gravity.START);
        hudLp.setMargins(dp(10), dp(10), dp(10), dp(10));
        root.addView(hudBadge, hudLp);

        // Full transparent draggable Virtual Mouse widget (hidden until toggled from ≡)
        virtualMouseBox = buildVirtualMouse();
        virtualMouseBox.setVisibility(View.GONE);
        FrameLayout.LayoutParams vmLp = new FrameLayout.LayoutParams(dp(168), dp(224),
                Gravity.BOTTOM | Gravity.START);
        vmLp.setMargins(dp(24), 0, 0, dp(24));
        root.addView(virtualMouseBox, vmLp);

        // Dim scrim to dismiss menu/shortcuts when tapping outside
        menuScrim = new View(this);
        menuScrim.setBackgroundColor(Color.parseColor("#44000000"));
        menuScrim.setVisibility(View.GONE);
        menuScrim.setOnClickListener(v -> closeAllOverlays());
        root.addView(menuScrim, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT));

        // Floating right-side three-line menu button (≡)
        TextView hamburger = new TextView(this);
        hamburger.setText("≡");
        hamburger.setTextSize(26);
        hamburger.setTypeface(null, Typeface.BOLD);
        hamburger.setTextColor(Color.WHITE);
        hamburger.setGravity(Gravity.CENTER);
        hamburger.setBackground(roundBg("#B80B0F17", 24, "#66FFFFFF", 1));
        hamburger.setOnClickListener(v -> toggleMenu());
        FrameLayout.LayoutParams hLp = new FrameLayout.LayoutParams(dp(46), dp(46),
                Gravity.END | Gravity.CENTER_VERTICAL);
        hLp.setMargins(0, 0, dp(12), 0);
        root.addView(hamburger, hLp);

        // Black transparent options box (opened by ≡)
        menuPanel = buildMenuPanel();
        menuPanel.setVisibility(View.GONE);
        FrameLayout.LayoutParams mpLp = new FrameLayout.LayoutParams(dp(236),
                FrameLayout.LayoutParams.WRAP_CONTENT, Gravity.END | Gravity.CENTER_VERTICAL);
        mpLp.setMargins(0, 0, dp(68), 0);
        root.addView(menuPanel, mpLp);

        // Keyboard Shortcuts popup box (opened by the circular Shortcuts button)
        shortcutsPanel = buildShortcutsPanel();
        shortcutsPanel.setVisibility(View.GONE);
        FrameLayout.LayoutParams spLp = new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.WRAP_CONTENT, FrameLayout.LayoutParams.WRAP_CONTENT,
                Gravity.CENTER);
        root.addView(shortcutsPanel, spLp);

        setContentView(root);
        startStatsLoop();
    }

    @SuppressLint("ClickableViewAccessibility")
    private LinearLayout buildVirtualMouse() {
        LinearLayout mouse = new LinearLayout(this);
        mouse.setOrientation(LinearLayout.VERTICAL);
        mouse.setBackground(roundBg("#8A090D16", 34, "#88FFFFFF", 1));
        mouse.setPadding(dp(8), dp(6), dp(8), dp(10));

        // Top drag handle bar to move the mouse widget anywhere + close X
        LinearLayout gripBar = new LinearLayout(this);
        gripBar.setOrientation(LinearLayout.HORIZONTAL);
        gripBar.setGravity(Gravity.CENTER_VERTICAL);
        gripBar.setPadding(dp(8), dp(2), dp(4), dp(4));

        TextView gripLbl = new TextView(this);
        gripLbl.setText("⋮⋮  Mouse");
        gripLbl.setTextColor(Color.parseColor("#CCF1F5F9"));
        gripLbl.setTextSize(10);
        gripLbl.setTypeface(null, Typeface.BOLD);
        gripBar.addView(gripLbl, new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));

        TextView closeX = new TextView(this);
        closeX.setText("✕");
        closeX.setTextColor(Color.parseColor("#DDFFFFFF"));
        closeX.setTextSize(13);
        closeX.setPadding(dp(8), dp(2), dp(6), dp(2));
        closeX.setOnClickListener(v -> setVirtualMouseVisible(false));
        gripBar.addView(closeX);

        gripBar.setOnTouchListener((v, ev) -> {
            if (ev.getActionMasked() == MotionEvent.ACTION_DOWN) {
                mouseDragRawX = ev.getRawX();
                mouseDragRawY = ev.getRawY();
                mouseStartX = mouse.getX();
                mouseStartY = mouse.getY();
                return true;
            }
            if (ev.getActionMasked() == MotionEvent.ACTION_MOVE) {
                float nx = Math.max(0f, Math.min(root.getWidth() - mouse.getWidth(),
                        mouseStartX + (ev.getRawX() - mouseDragRawX)));
                float ny = Math.max(0f, Math.min(root.getHeight() - mouse.getHeight(),
                        mouseStartY + (ev.getRawY() - mouseDragRawY)));
                mouse.setX(nx);
                mouse.setY(ny);
                return true;
            }
            return true;
        });
        mouse.addView(gripBar);

        // Top buttons row: [ Left Click | Scroll Wheel | Right Click ]
        LinearLayout btnRow = new LinearLayout(this);
        btnRow.setOrientation(LinearLayout.HORIZONTAL);
        LinearLayout.LayoutParams brLp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, dp(64));
        brLp.bottomMargin = dp(6);
        btnRow.setLayoutParams(brLp);

        // Left Click (tap = left click, hold = Drag Lock toggle)
        mouseLeftBtn = new TextView(this);
        mouseLeftBtn.setText("L");
        mouseLeftBtn.setTextSize(16);
        mouseLeftBtn.setTypeface(null, Typeface.BOLD);
        mouseLeftBtn.setTextColor(Color.WHITE);
        mouseLeftBtn.setGravity(Gravity.CENTER);
        mouseLeftBtn.setBackground(roundBg("#551E293B", 22, "#77FFFFFF", 1));
        mouseLeftBtn.setOnClickListener(v -> {
            if (dragLocked) {
                dragLocked = false;
                mouseLeftBtn.setBackground(roundBg("#551E293B", 22, "#77FFFFFF", 1));
                mouseLockBadge.setVisibility(View.GONE);
                sendMouse("MOUSE_UP", cursorX, cursorY);
            } else {
                sendInputClick("left", cursorX, cursorY, 1);
                mouseLeftBtn.setBackground(roundBg("#AA3B82F6", 22, "#FFFFFFFF", 1));
                main.postDelayed(() -> {
                    if (!dragLocked) mouseLeftBtn.setBackground(roundBg("#551E293B", 22, "#77FFFFFF", 1));
                }, 90);
            }
        });
        mouseLeftBtn.setOnLongClickListener(v -> {
            dragLocked = !dragLocked;
            if (dragLocked) {
                mouseLeftBtn.setBackground(roundBg("#CC2563EB", 22, "#FFFFFFFF", 1));
                mouseLockBadge.setVisibility(View.VISIBLE);
                sendMouse("MOUSE_DOWN", cursorX, cursorY);
                Toast.makeText(this, "Drag Lock ON (tap L to drop)", Toast.LENGTH_SHORT).show();
            } else {
                mouseLeftBtn.setBackground(roundBg("#551E293B", 22, "#77FFFFFF", 1));
                mouseLockBadge.setVisibility(View.GONE);
                sendMouse("MOUSE_UP", cursorX, cursorY);
            }
            return true;
        });
        btnRow.addView(mouseLeftBtn, new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.MATCH_PARENT, 1f));

        // Center Scroll Wheel strip
        TextView wheel = new TextView(this);
        wheel.setText("⇅");
        wheel.setTextSize(15);
        wheel.setTextColor(Color.parseColor("#E2E8F0"));
        wheel.setGravity(Gravity.CENTER);
        wheel.setBackground(roundBg("#880F172A", 14, "#88FFFFFF", 1));
        LinearLayout.LayoutParams wLp = new LinearLayout.LayoutParams(dp(28), LinearLayout.LayoutParams.MATCH_PARENT);
        wLp.setMargins(dp(4), 0, dp(4), 0);
        wheel.setOnTouchListener((v, ev) -> {
            if (ev.getActionMasked() == MotionEvent.ACTION_DOWN) {
                lastScrollY = ev.getY();
                scrollAccum = 0f;
                return true;
            }
            if (ev.getActionMasked() == MotionEvent.ACTION_MOVE) {
                float dy = lastScrollY - ev.getY();
                lastScrollY = ev.getY();
                scrollAccum += dy;
                float step = dp(10);
                if (Math.abs(scrollAccum) >= step) {
                    int ticks = Math.round(scrollAccum / step);
                    scrollAccum -= ticks * step;
                    sendScroll(0, ticks);
                }
                return true;
            }
            return true;
        });
        btnRow.addView(wheel, wLp);

        // Right Click
        TextView mouseRightBtn = new TextView(this);
        mouseRightBtn.setText("R");
        mouseRightBtn.setTextSize(16);
        mouseRightBtn.setTypeface(null, Typeface.BOLD);
        mouseRightBtn.setTextColor(Color.WHITE);
        mouseRightBtn.setGravity(Gravity.CENTER);
        mouseRightBtn.setBackground(roundBg("#551E293B", 22, "#77FFFFFF", 1));
        mouseRightBtn.setOnClickListener(v -> {
            sendInputClick("right", cursorX, cursorY, 1);
            mouseRightBtn.setBackground(roundBg("#AA8B5CF6", 22, "#FFFFFFFF", 1));
            main.postDelayed(() -> mouseRightBtn.setBackground(roundBg("#551E293B", 22, "#77FFFFFF", 1)), 90);
        });
        btnRow.addView(mouseRightBtn, new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.MATCH_PARENT, 1f));
        mouse.addView(btnRow);

        // Main smooth mouse pad body (slide finger here to move the arrow cursor!)
        FrameLayout pad = new FrameLayout(this);
        pad.setBackground(roundBg("#441E293B", 24, "#55FFFFFF", 1));
        TextView padLbl = new TextView(this);
        padLbl.setText("Slide to move\nTap = Left Click");
        padLbl.setTextColor(Color.parseColor("#88E2E8F0"));
        padLbl.setTextSize(10);
        padLbl.setGravity(Gravity.CENTER);
        pad.addView(padLbl, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.WRAP_CONTENT, FrameLayout.LayoutParams.WRAP_CONTENT, Gravity.CENTER));

        mouseLockBadge = new TextView(this);
        mouseLockBadge.setText("DRAG LOCK");
        mouseLockBadge.setTextSize(9);
        mouseLockBadge.setTextColor(Color.parseColor("#FDE68A"));
        mouseLockBadge.setVisibility(View.GONE);
        FrameLayout.LayoutParams lkLp = new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.WRAP_CONTENT, FrameLayout.LayoutParams.WRAP_CONTENT,
                Gravity.BOTTOM | Gravity.CENTER_HORIZONTAL);
        lkLp.bottomMargin = dp(6);
        pad.addView(mouseLockBadge, lkLp);

        pad.setOnTouchListener((v, ev) -> {
            int action = ev.getActionMasked();
            if (action == MotionEvent.ACTION_DOWN) {
                lastTouchX = ev.getX();
                lastTouchY = ev.getY();
                downX = lastTouchX;
                downY = lastTouchY;
                downTimeMs = System.currentTimeMillis();
                return true;
            }
            if (action == MotionEvent.ACTION_MOVE) {
                float dx = (ev.getX() - lastTouchX) * mouseSensitivity / (Math.max(1f, dp(170)) * zoom);
                float dy = (ev.getY() - lastTouchY) * mouseSensitivity / (Math.max(1f, dp(105)) * zoom);
                lastTouchX = ev.getX();
                lastTouchY = ev.getY();
                cursorX = clamp01(cursorX + dx);
                cursorY = clamp01(cursorY + dy);
                updateArrowCursor();
                queueMove(cursorX, cursorY);
                return true;
            }
            if (action == MotionEvent.ACTION_UP) {
                long dt = System.currentTimeMillis() - downTimeMs;
                float dist = (float) Math.hypot(ev.getX() - downX, ev.getY() - downY);
                if (dt < 240 && dist < touchSlopPx) {
                    long now = System.currentTimeMillis();
                    int clicks = (now - lastTapMs < 300) ? 2 : 1;
                    lastTapMs = now;
                    sendInputClick("left", cursorX, cursorY, clicks);
                }
                return true;
            }
            return true;
        });

        mouse.addView(pad, new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f));
        return mouse;
    }

    private void setVirtualMouseVisible(boolean show) {
        virtualMouseVisible = show;
        virtualMouseBox.setVisibility(show ? View.VISIBLE : View.GONE);
        if (menuMouseBtn != null) {
            menuMouseBtn.setText(show ? "Virtual Mouse: ON" : "Virtual Mouse: OFF");
        }
        if (show) {
            updateArrowCursor();
            arrowCursor.setVisibility(View.VISIBLE);
        } else {
            if (dragLocked) {
                dragLocked = false;
                sendMouse("MOUSE_UP", cursorX, cursorY);
            }
            if (!trackpadMode) arrowCursor.setVisibility(View.GONE);
        }
    }

    private LinearLayout buildMenuPanel() {
        LinearLayout box = new LinearLayout(this);
        box.setOrientation(LinearLayout.VERTICAL);
        box.setBackground(roundBg("#D9080B12", 16, "#55FFFFFF", 1));
        box.setPadding(dp(12), dp(12), dp(12), dp(12));

        TextView header = new TextView(this);
        header.setText("Controls");
        header.setTextColor(Color.parseColor("#CBD5E1"));
        header.setTextSize(12);
        header.setTypeface(null, Typeface.BOLD);
        header.setPadding(dp(4), 0, dp(4), dp(8));
        box.addView(header);

        menuMouseBtn = menuRow("Virtual Mouse: OFF", () -> {
            setVirtualMouseVisible(!virtualMouseVisible);
            closeAllOverlays();
        });
        box.addView(menuMouseBtn);

        menuModeBtn = menuRow("Mode: Direct Touch", () -> {
            trackpadMode = !trackpadMode;
            menuModeBtn.setText(trackpadMode ? "Mode: Full Trackpad" : "Mode: Direct Touch");
            if (trackpadMode || virtualMouseVisible) {
                updateArrowCursor();
                arrowCursor.setVisibility(View.VISIBLE);
            } else {
                arrowCursor.setVisibility(View.GONE);
            }
            Toast.makeText(this, trackpadMode ? "Full Trackpad ON" : "Direct Touch ON", Toast.LENGTH_SHORT).show();
        });
        box.addView(menuModeBtn);

        menuSensBtn = menuRow("Mouse Speed: Normal", () -> {
            sensIdx = (sensIdx + 1) % 3;
            if (sensIdx == 0) {
                mouseSensitivity = 0.6f;
                menuSensBtn.setText("Mouse Speed: Slow");
            } else if (sensIdx == 1) {
                mouseSensitivity = 1.0f;
                menuSensBtn.setText("Mouse Speed: Normal");
            } else {
                mouseSensitivity = 1.6f;
                menuSensBtn.setText("Mouse Speed: Fast");
            }
        });
        box.addView(menuSensBtn);

        box.addView(menuRow("Right Click", () -> {
            sendInputClick("right", cursorX, cursorY, 1);
            closeAllOverlays();
        }));
        box.addView(menuRow("Type Text (Keyboard)", () -> {
            closeAllOverlays();
            openKeyboardDialog();
        }));
        box.addView(menuRow("Reset Zoom (1.0×)", () -> {
            zoom = 1f;
            panX = 0f;
            panY = 0f;
            applyTransform();
            closeAllOverlays();
        }));

        // Circular Shortcuts button inside the transparent menu box
        LinearLayout scRow = new LinearLayout(this);
        scRow.setOrientation(LinearLayout.HORIZONTAL);
        scRow.setGravity(Gravity.CENTER_VERTICAL);
        scRow.setPadding(dp(4), dp(8), dp(4), dp(8));
        scRow.setOnClickListener(v -> {
            menuPanel.setVisibility(View.GONE);
            shortcutsPanel.setVisibility(View.VISIBLE);
            menuScrim.setVisibility(View.VISIBLE);
        });

        TextView circle = new TextView(this);
        circle.setText("⌘");
        circle.setTextSize(20);
        circle.setTextColor(Color.WHITE);
        circle.setGravity(Gravity.CENTER);
        circle.setBackground(roundBg("#FF2563EB", 24, "#88FFFFFF", 1));
        LinearLayout.LayoutParams cLp = new LinearLayout.LayoutParams(dp(42), dp(42));
        cLp.rightMargin = dp(10);
        scRow.addView(circle, cLp);

        TextView scLbl = new TextView(this);
        scLbl.setText("Shortcuts");
        scLbl.setTextColor(Color.WHITE);
        scLbl.setTextSize(14);
        scLbl.setTypeface(null, Typeface.BOLD);
        scRow.addView(scLbl);
        box.addView(scRow);

        TextView exitBtn = menuRow("Exit Viewer", this::finish);
        exitBtn.setTextColor(Color.parseColor("#FCA5A5"));
        box.addView(exitBtn);

        return box;
    }

    private TextView menuRow(String text, Runnable action) {
        TextView tv = new TextView(this);
        tv.setText(text);
        tv.setTextColor(Color.WHITE);
        tv.setTextSize(13);
        tv.setBackground(roundBg("#331E293B", 10, "#22FFFFFF", 1));
        tv.setPadding(dp(12), dp(8), dp(12), dp(8));
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
        lp.bottomMargin = dp(5);
        tv.setLayoutParams(lp);
        tv.setOnClickListener(v -> action.run());
        return tv;
    }

    private LinearLayout buildShortcutsPanel() {
        LinearLayout outer = new LinearLayout(this);
        outer.setOrientation(LinearLayout.VERTICAL);
        outer.setBackground(roundBg("#E6080B12", 16, "#66FFFFFF", 1));
        outer.setPadding(dp(14), dp(12), dp(14), dp(14));

        LinearLayout top = new LinearLayout(this);
        top.setOrientation(LinearLayout.HORIZONTAL);
        top.setGravity(Gravity.CENTER_VERTICAL);
        TextView title = new TextView(this);
        title.setText("Keyboard Shortcuts");
        title.setTextColor(Color.WHITE);
        title.setTextSize(14);
        title.setTypeface(null, Typeface.BOLD);
        top.addView(title, new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f));

        TextView close = new TextView(this);
        close.setText("✕");
        close.setTextColor(Color.parseColor("#CBD5E1"));
        close.setTextSize(18);
        close.setPadding(dp(10), 0, dp(2), 0);
        close.setOnClickListener(v -> closeAllOverlays());
        top.addView(close);
        outer.addView(top);

        ScrollView sc = new ScrollView(this);
        GridLayout grid = new GridLayout(this);
        grid.setColumnCount(4);
        grid.setPadding(0, dp(10), 0, 0);
        sc.addView(grid);
        outer.addView(sc);

        Object[][] items = new Object[][]{
                {"Esc", (Runnable) () -> sendKey("esc")},
                {"Enter", (Runnable) () -> sendKey("enter")},
                {"Bksp", (Runnable) () -> sendKey("backspace")},
                {"Tab", (Runnable) () -> sendKey("tab")},
                {"Ctrl+C", (Runnable) () -> sendHotkey("ctrl", "c")},
                {"Ctrl+V", (Runnable) () -> sendHotkey("ctrl", "v")},
                {"Ctrl+Z", (Runnable) () -> sendHotkey("ctrl", "z")},
                {"Ctrl+A", (Runnable) () -> sendHotkey("ctrl", "a")},
                {"Ctrl+S", (Runnable) () -> sendHotkey("ctrl", "s")},
                {"Win+D", (Runnable) () -> sendHotkey("win", "d")},
                {"Alt+Tab", (Runnable) () -> sendHotkey("alt", "tab")},
                {"F11", (Runnable) () -> sendKey("f11")},
                {"←", (Runnable) () -> sendKey("left")},
                {"↑", (Runnable) () -> sendKey("up")},
                {"↓", (Runnable) () -> sendKey("down")},
                {"→", (Runnable) () -> sendKey("right")},
        };
        for (Object[] it : items) {
            Button b = new Button(this);
            b.setText((String) it[0]);
            b.setAllCaps(false);
            b.setTextSize(12);
            b.setTextColor(Color.WHITE);
            b.setBackground(roundBg("#CC1E293B", 10, "#44FFFFFF", 1));
            b.setMinWidth(0);
            b.setMinimumWidth(0);
            b.setPadding(dp(12), dp(8), dp(12), dp(8));
            b.setOnClickListener(v -> ((Runnable) it[1]).run());
            GridLayout.LayoutParams glp = new GridLayout.LayoutParams();
            glp.width = dp(82);
            glp.height = dp(42);
            glp.setMargins(dp(4), dp(4), dp(4), dp(4));
            grid.addView(b, glp);
        }
        return outer;
    }

    private void toggleMenu() {
        boolean show = menuPanel.getVisibility() != View.VISIBLE;
        shortcutsPanel.setVisibility(View.GONE);
        menuPanel.setVisibility(show ? View.VISIBLE : View.GONE);
        menuScrim.setVisibility(show ? View.VISIBLE : View.GONE);
    }

    private void closeAllOverlays() {
        menuPanel.setVisibility(View.GONE);
        shortcutsPanel.setVisibility(View.GONE);
        menuScrim.setVisibility(View.GONE);
    }

    private void applyTransform() {
        if (viewW <= 1f || viewH <= 1f || videoWidth <= 0 || videoHeight <= 0) return;

        float videoAspect = (float) videoWidth / (float) videoHeight;
        float viewAspect = viewW / viewH;
        if (viewAspect > videoAspect) {
            fitHeight = viewH;
            fitWidth = viewH * videoAspect;
            fitLeft = (viewW - fitWidth) / 2f;
            fitTop = 0f;
        } else {
            fitWidth = viewW;
            fitHeight = viewW / videoAspect;
            fitLeft = 0f;
            fitTop = (viewH - fitHeight) / 2f;
        }

        float scaledW = fitWidth * zoom;
        float scaledH = fitHeight * zoom;
        if (scaledW <= viewW) {
            panX = (viewW - scaledW) / 2f;
        } else {
            panX = Math.max(viewW - scaledW, Math.min(0f, panX));
        }
        if (scaledH <= viewH) {
            panY = (viewH - scaledH) / 2f;
        } else {
            panY = Math.max(viewH - scaledH, Math.min(0f, panY));
        }

        drawMatrix.reset();
        drawMatrix.setScale(scaledW / viewW, scaledH / viewH);
        drawMatrix.postTranslate(panX, panY);
        drawMatrix.invert(inverseMatrix);
        main.post(() -> {
            textureView.setTransform(drawMatrix);
            if (virtualMouseVisible || trackpadMode) updateArrowCursor();
        });
    }

    private void updateArrowCursor() {
        if (arrowCursor == null) return;
        float[] pt = new float[]{cursorX * viewW, cursorY * viewH};
        drawMatrix.mapPoints(pt);
        arrowCursor.setX(pt[0] - dp(2));
        arrowCursor.setY(pt[1] - dp(2));
        arrowCursor.setVisibility(View.VISIBLE);
    }

    private void flashTapDot(float normX, float normY) {
        if (tapDot == null) return;
        float[] pt = new float[]{normX * viewW, normY * viewH};
        drawMatrix.mapPoints(pt);
        main.post(() -> {
            tapDot.setX(pt[0] - dp(9));
            tapDot.setY(pt[1] - dp(9));
            tapDot.setVisibility(View.VISIBLE);
            main.removeCallbacks(hideTapDotTask);
            main.postDelayed(hideTapDotTask, 220);
        });
    }

    private float[] viewPointToPcNorm(float vx, float vy) {
        float[] pt = new float[]{vx, vy};
        inverseMatrix.mapPoints(pt);
        float nx = pt[0] / viewW;
        float ny = pt[1] / viewH;
        if (nx < 0f || nx > 1f || ny < 0f || ny > 1f) return null;
        return new float[]{nx, ny};
    }

    private void hideSystemUi() {
        getWindow().getDecorView().setSystemUiVisibility(
                View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY
                        | View.SYSTEM_UI_FLAG_FULLSCREEN
                        | View.SYSTEM_UI_FLAG_HIDE_NAVIGATION
                        | View.SYSTEM_UI_FLAG_LAYOUT_STABLE
                        | View.SYSTEM_UI_FLAG_LAYOUT_FULLSCREEN
                        | View.SYSTEM_UI_FLAG_LAYOUT_HIDE_NAVIGATION);
    }

    private void startStatsLoop() {
        main.postDelayed(new Runnable() {
            @Override
            public void run() {
                if (!running) return;
                int fps = framesDecoded.getAndSet(0);
                long kbps = (bytesReceived.getAndSet(0) * 8L) / 1024L;
                String modeTag = udpTag != null ? "UDP" : "TCP";
                String ctrlTag = pcControlEnabled ? "" : " · PAUSED ON PC";
                String netTag = (pcRemoteHost != null && pcRemoteHost.equals(pcHost)) ? "REMOTE" : "LAN";
                String rcTag = reconnecting ? " · TRYING " + pcHost : "";
                hudBadge.setText(String.format(Locale.US, "%s · %dx%d · %dfps · %dkbps · %.1f× · %s/%s%s%s",
                        netTag, videoWidth, videoHeight, fps, kbps, zoom, captureKind, modeTag, ctrlTag, rcTag));
                hudBadge.setTextColor(Color.parseColor(!pcControlEnabled ? "#FDE68A" : (reconnecting ? "#FCA5A5" : "#E2E8F0")));
                main.postDelayed(this, 1000);
            }
        }, 1000);
    }

    @Override
    public void onSurfaceTextureAvailable(SurfaceTexture surface, int width, int height) {
        viewW = Math.max(1f, width);
        viewH = Math.max(1f, height);
        videoSurface = new Surface(surface);
        applyTransform();
        pickBestHostAndConnect();
    }

    @Override
    public void onSurfaceTextureSizeChanged(SurfaceTexture surface, int width, int height) {
        viewW = Math.max(1f, width);
        viewH = Math.max(1f, height);
        applyTransform();
    }

    @Override
    public boolean onSurfaceTextureDestroyed(SurfaceTexture surface) {
        videoSurface = null;
        releaseDecoder();
        return true;
    }

    @Override
    public void onSurfaceTextureUpdated(SurfaceTexture surface) {
    }

    private long lastFlipMs = 0L;

    private void pickBestHostAndConnect() {
        new Thread(() -> {
            // Fast 700ms TCP reachability probe so Remote/LAN picks the right IP immediately!
            if (pcLanHost != null && !pcLanHost.isEmpty() && canTcpConnect(pcLanHost, pcPort, 700)) {
                pcHost = pcLanHost;
            } else if (pcRemoteHost != null && !pcRemoteHost.isEmpty() && canTcpConnect(pcRemoteHost, pcPort, 1500)) {
                pcHost = pcRemoteHost;
            } else {
                pcHost = (pcRemoteHost != null && !pcRemoteHost.isEmpty()) ? pcRemoteHost : pcLanHost;
            }
            if (inputHandler != null) {
                inputHandler.post(() -> {
                    try {
                        pcInetAddr = InetAddress.getByName(pcHost);
                    } catch (Exception ignored) {
                    }
                });
            }
            main.post(() -> {
                if (running && videoSurface != null) connectSockets();
            });
        }, "mc-host-probe").start();
    }

    private boolean canTcpConnect(String host, int port, int timeoutMs) {
        try (java.net.Socket s = new java.net.Socket()) {
            s.connect(new java.net.InetSocketAddress(host, port), timeoutMs);
            return true;
        } catch (Exception e) {
            return false;
        }
    }

    private synchronized void scheduleReconnect() {
        if (!running) return;
        reconnecting = true;
        long now = System.currentTimeMillis();
        // Flip at most ONCE per 1200ms so dual-socket failure never double-flips back to dead IP!
        if (now - lastFlipMs > 1200L
                && pcRemoteHost != null && !pcRemoteHost.isEmpty()
                && pcLanHost != null && !pcLanHost.isEmpty()) {
            lastFlipMs = now;
            pcHost = pcHost.equals(pcLanHost) ? pcRemoteHost : pcLanHost;
            if (inputHandler != null) {
                inputHandler.post(() -> {
                    try {
                        pcInetAddr = InetAddress.getByName(pcHost);
                    } catch (Exception ignored) {
                    }
                });
            }
        }
        main.removeCallbacks(reconnectTask);
        main.postDelayed(reconnectTask, 1500);
    }

    private void ensureConnected() {
        if (!running || videoSurface == null) return;
        connectSockets();
    }

    private void connectSockets() {
        if (!running) return;
        if (ctrlWs == null) {
            String ctrlUrl = "ws://" + pcHost + ":" + pcPort + "/ws/device?device_id=" + deviceId + "&token=" + token;
            ctrlWs = http.newWebSocket(new Request.Builder().url(ctrlUrl).build(), new WebSocketListener() {
                @Override
                public void onOpen(WebSocket ws, Response r) {
                    reconnecting = (streamWs == null);
                }

                @Override
                public void onMessage(WebSocket ws, String text) {
                    try {
                        JSONObject msg = CryptoProtocol.decryptJson(aesKey, new JSONObject(text));
                        String t = msg.optString("type");
                        if ("HELLO".equals(t)) {
                            if (msg.has("udp_port")) udpPort = msg.optInt("udp_port", 8766);
                            if (msg.has("udp_tag")) udpTag = CryptoProtocol.b64d(msg.getString("udp_tag"));
                            pcControlEnabled = msg.optBoolean("remote_control_enabled", true);
                        } else if ("CONTROL_STATE".equals(t)) {
                            pcControlEnabled = msg.optBoolean("remote_control_enabled", true);
                        }
                    } catch (Exception ignored) {
                    }
                }

                @Override
                public void onClosed(WebSocket ws, int code, String reason) {
                    if (ctrlWs == ws) ctrlWs = null;
                    scheduleReconnect();
                }

                @Override
                public void onFailure(WebSocket ws, Throwable t, Response r) {
                    if (ctrlWs == ws) ctrlWs = null;
                    scheduleReconnect();
                }
            });
        }
        if (streamWs == null) {
            String streamUrl = "ws://" + pcHost + ":" + pcPort + "/ws/pc-screen?device_id=" + deviceId
                    + "&token=" + token + "&profile=" + profile;
            streamWs = http.newWebSocket(new Request.Builder().url(streamUrl).build(), new WebSocketListener() {
                @Override
                public void onOpen(WebSocket ws, Response r) {
                    reconnecting = false;
                }

                @Override
                public void onMessage(WebSocket ws, String text) {
                    try {
                        JSONObject msg = new JSONObject(text);
                        if ("VIDEO_CONFIG".equals(msg.optString("type"))) {
                            videoWidth = msg.optInt("width", 1280);
                            videoHeight = msg.optInt("height", 720);
                            captureKind = msg.optString("capture", "dda");
                            main.post(RemotePcActivity.this::applyTransform);
                        }
                    } catch (Exception ignored) {
                    }
                }

                @Override
                public void onMessage(WebSocket ws, ByteString bytes) {
                    bytesReceived.addAndGet(bytes.size());
                    onAnnexBBytes(bytes.toByteArray());
                }

                @Override
                public void onClosed(WebSocket ws, int code, String reason) {
                    if (streamWs == ws) streamWs = null;
                    releaseDecoder();
                    sps = null;
                    pps = null;
                    annexBuffer.reset();
                    scheduleReconnect();
                }

                @Override
                public void onFailure(WebSocket ws, Throwable t, Response r) {
                    if (streamWs == ws) streamWs = null;
                    releaseDecoder();
                    sps = null;
                    pps = null;
                    annexBuffer.reset();
                    scheduleReconnect();
                }
            });
        }
    }

    private void onAnnexBBytes(byte[] chunk) {
        if (annexBuffer.size() > 2 * 1024 * 1024) {
            annexBuffer.reset();
        }
        annexBuffer.write(chunk, 0, chunk.length);
        byte[] data = annexBuffer.toByteArray();
        int len = data.length;
        int start = findStartCode(data, 0, len);
        if (start < 0) return;

        int consumed = 0;
        while (start >= 0) {
            int scLen = (start + 3 < len && data[start + 2] == 0 && data[start + 3] == 1) ? 4 : 3;
            int next = findStartCode(data, start + scLen, len);
            if (next < 0) {
                consumed = start;
                break;
            }
            byte[] nal = Arrays.copyOfRange(data, start, next);
            handleNalUnit(nal, scLen);
            consumed = next;
            start = next;
        }
        annexBuffer.reset();
        if (consumed < len) {
            annexBuffer.write(data, consumed, len - consumed);
        }
    }

    private int findStartCode(byte[] buf, int from, int limit) {
        for (int i = from; i <= limit - 4; i++) {
            if (buf[i] == 0 && buf[i + 1] == 0) {
                if (buf[i + 2] == 1) return i;
                if (buf[i + 2] == 0 && buf[i + 3] == 1) return i;
            }
        }
        return -1;
    }

    private void handleNalUnit(byte[] nalWithStartCode, int scLen) {
        if (nalWithStartCode.length <= scLen) return;
        int nalType = nalWithStartCode[scLen] & 0x1F;
        if (nalType == 7) {
            sps = nalWithStartCode;
            maybeInitDecoder();
            return;
        }
        if (nalType == 8) {
            pps = nalWithStartCode;
            maybeInitDecoder();
            return;
        }
        synchronized (codecLock) {
            if (decoder == null) return;
            try {
                int inIdx = decoder.dequeueInputBuffer(4000);
                if (inIdx >= 0) {
                    ByteBuffer inBuf = decoder.getInputBuffer(inIdx);
                    if (inBuf != null) {
                        inBuf.clear();
                        inBuf.put(nalWithStartCode);
                        int flags = (nalType == 5) ? MediaCodec.BUFFER_FLAG_KEY_FRAME : 0;
                        long tsUs = System.nanoTime() / 1000L;
                        decoder.queueInputBuffer(inIdx, 0, nalWithStartCode.length, tsUs, flags);
                    }
                }
                // Drain ALL ready output buffers immediately (zero extra frame buffering!)
                MediaCodec.BufferInfo info = new MediaCodec.BufferInfo();
                int outIdx = decoder.dequeueOutputBuffer(info, 0);
                while (outIdx >= 0) {
                    decoder.releaseOutputBuffer(outIdx, true);
                    framesDecoded.incrementAndGet();
                    outIdx = decoder.dequeueOutputBuffer(info, 0);
                }
            } catch (Exception ignored) {
            }
        }
    }

    private boolean lowLatencySupported = true;

    private void maybeInitDecoder() {
        if (sps == null || pps == null || videoSurface == null) return;
        synchronized (codecLock) {
            if (decoder != null) return;
            MediaCodec mc = null;
            try {
                MediaFormat fmt = MediaFormat.createVideoFormat("video/avc", videoWidth, videoHeight);
                fmt.setByteBuffer("csd-0", ByteBuffer.wrap(sps));
                fmt.setByteBuffer("csd-1", ByteBuffer.wrap(pps));
                fmt.setInteger(MediaFormat.KEY_MAX_INPUT_SIZE, 512 * 1024);
                if (lowLatencySupported && Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                    fmt.setInteger(MediaFormat.KEY_LOW_LATENCY, 1);
                }
                mc = MediaCodec.createDecoderByType("video/avc");
                try {
                    mc.configure(fmt, videoSurface, null, 0);
                } catch (Exception firstErr) {
                    // Older SoCs (e.g. Unisoc OMX.sprd.h264.decoder) reject KEY_LOW_LATENCY (err -1010)
                    try { mc.release(); } catch (Exception ignored) {}
                    lowLatencySupported = false;
                    MediaFormat fallbackFmt = MediaFormat.createVideoFormat("video/avc", videoWidth, videoHeight);
                    fallbackFmt.setByteBuffer("csd-0", ByteBuffer.wrap(sps));
                    fallbackFmt.setByteBuffer("csd-1", ByteBuffer.wrap(pps));
                    fallbackFmt.setInteger(MediaFormat.KEY_MAX_INPUT_SIZE, 512 * 1024);
                    mc = MediaCodec.createDecoderByType("video/avc");
                    mc.configure(fallbackFmt, videoSurface, null, 0);
                }
                mc.start();
                decoder = mc;
            } catch (Exception e) {
                if (mc != null) {
                    try { mc.release(); } catch (Exception ignored) {}
                }
                main.post(() -> hudBadge.setText("Decoder error: " + e.getMessage()));
            }
        }
    }

    private void releaseDecoder() {
        synchronized (codecLock) {
            if (decoder != null) {
                try { decoder.stop(); } catch (Exception ignored) {}
                try { decoder.release(); } catch (Exception ignored) {}
                decoder = null;
            }
        }
    }

    private boolean onVideoTouch(View v, MotionEvent ev) {
        if (menuPanel.getVisibility() == View.VISIBLE || shortcutsPanel.getVisibility() == View.VISIBLE) {
            closeAllOverlays();
            return true;
        }

        scaleDetector.onTouchEvent(ev);
        int action = ev.getActionMasked();
        int pointers = ev.getPointerCount();

        if (pointers >= 2) {
            main.removeCallbacks(longPressTask);
            if (!multiTouchActive) {
                multiTouchActive = true;
                if (dragging) {
                    sendMouse("MOUSE_UP", cursorX, cursorY);
                    dragging = false;
                }
                lastPanMidX = (ev.getX(0) + ev.getX(1)) / 2f;
                lastPanMidY = (ev.getY(0) + ev.getY(1)) / 2f;
            } else if (action == MotionEvent.ACTION_MOVE) {
                float midX = (ev.getX(0) + ev.getX(1)) / 2f;
                float midY = (ev.getY(0) + ev.getY(1)) / 2f;
                panX += (midX - lastPanMidX);
                panY += (midY - lastPanMidY);
                lastPanMidX = midX;
                lastPanMidY = midY;
                applyTransform();
            }
            return true;
        }

        if (multiTouchActive) {
            if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) {
                multiTouchActive = false;
            }
            return true;
        }

        // Full-screen Trackpad mode
        if (trackpadMode) {
            if (action == MotionEvent.ACTION_DOWN) {
                lastTouchX = ev.getX();
                lastTouchY = ev.getY();
                downX = lastTouchX;
                downY = lastTouchY;
                downTimeMs = System.currentTimeMillis();
            } else if (action == MotionEvent.ACTION_MOVE) {
                float dx = (ev.getX() - lastTouchX) * mouseSensitivity / (Math.max(1f, viewW) * 0.65f * zoom);
                float dy = (ev.getY() - lastTouchY) * mouseSensitivity / (Math.max(1f, viewH) * 0.65f * zoom);
                lastTouchX = ev.getX();
                lastTouchY = ev.getY();
                cursorX = clamp01(cursorX + dx);
                cursorY = clamp01(cursorY + dy);
                updateArrowCursor();
                queueMove(cursorX, cursorY);
            } else if (action == MotionEvent.ACTION_UP) {
                long dt = System.currentTimeMillis() - downTimeMs;
                float dist = (float) Math.hypot(ev.getX() - downX, ev.getY() - downY);
                if (dt < 240 && dist < touchSlopPx) {
                    long now = System.currentTimeMillis();
                    int clicks = (now - lastTapMs < 300) ? 2 : 1;
                    lastTapMs = now;
                    sendInputClick("left", cursorX, cursorY, clicks);
                }
            }
            return true;
        }

        // Direct touch mode using exact inverse zoom/pan/aspect matrix
        float[] norm = viewPointToPcNorm(ev.getX(), ev.getY());
        if (norm == null) return true;
        float nx = norm[0];
        float ny = norm[1];
        cursorX = nx;
        cursorY = ny;
        if (virtualMouseVisible) updateArrowCursor();

        if (action == MotionEvent.ACTION_DOWN) {
            flashTapDot(nx, ny);
            downX = ev.getX();
            downY = ev.getY();
            downTimeMs = System.currentTimeMillis();
            dragging = false;
            main.postDelayed(longPressTask, 550);
        } else if (action == MotionEvent.ACTION_MOVE) {
            float dist = (float) Math.hypot(ev.getX() - downX, ev.getY() - downY);
            if (dist > touchSlopPx && !dragging) {
                main.removeCallbacks(longPressTask);
                dragging = true;
                sendMouse("MOUSE_DOWN", nx, ny);
            } else if (dragging) {
                queueMove(nx, ny);
            }
        } else if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) {
            main.removeCallbacks(longPressTask);
            if (dragging) {
                sendMouse("MOUSE_UP", nx, ny);
                dragging = false;
            } else if (action == MotionEvent.ACTION_UP) {
                long now = System.currentTimeMillis();
                int clicks = (now - lastTapMs < 300) ? 2 : 1;
                lastTapMs = now;
                sendInputClick("left", nx, ny, clicks);
            }
        }
        return true;
    }

    private float clamp01(float v) {
        return Math.max(0f, Math.min(1f, v));
    }

    /** Coalesces rapid finger moves into a single latest-position slot (zero rubber-banding!). */
    private void queueMove(float x, float y) {
        pendingMoveX = x;
        pendingMoveY = y;
        if (movePending.compareAndSet(false, true) && inputHandler != null) {
            inputHandler.post(flushMoveTask);
        }
    }

    private void flushLatestMove() {
        movePending.set(false);
        float x = pendingMoveX;
        float y = pendingMoveY;
        int xu = Math.max(0, Math.min(65535, Math.round(clamp01(x) * 65535f)));
        int yu = Math.max(0, Math.min(65535, Math.round(clamp01(y) * 65535f)));
        try {
            byte[] tag = udpTag;
            if (tag != null && udpSocket != null && pcInetAddr != null && fastEnc != null) {
                int seq = udpSeq.getAndIncrement();
                byte[] pkt = new byte[]{
                        (byte) ((seq >> 24) & 0xFF), (byte) ((seq >> 16) & 0xFF),
                        (byte) ((seq >> 8) & 0xFF), (byte) (seq & 0xFF),
                        UIBC_MOVE, 0x10,
                        (byte) ((xu >> 8) & 0xFF), (byte) (xu & 0xFF),
                        (byte) ((yu >> 8) & 0xFF), (byte) (yu & 0xFF),
                        0, 0
                };
                byte[] enc = fastEnc.encryptUdp(tag, pkt);
                udpSocket.send(new DatagramPacket(enc, enc.length, pcInetAddr, udpPort));
                return;
            }
        } catch (Exception ignored) {
        }
        sendUibcTcp(UIBC_MOVE, 0, 1, x, y, (short) 0);
    }

    private void sendUibcTcp(byte type, int btnCode, int count, float x, float y, short data) {
        WebSocket ws = ctrlWs;
        if (ws == null || inputHandler == null) return;
        final int xu = Math.max(0, Math.min(65535, Math.round(clamp01(x) * 65535f)));
        final int yu = Math.max(0, Math.min(65535, Math.round(clamp01(y) * 65535f)));
        final byte flags = (byte) (((count & 0x0F) << 4) | (btnCode & 0x03));
        inputHandler.post(() -> {
            try {
                byte[] pkt = new byte[]{
                        type, flags,
                        (byte) ((xu >> 8) & 0xFF), (byte) (xu & 0xFF),
                        (byte) ((yu >> 8) & 0xFF), (byte) (yu & 0xFF),
                        (byte) ((data >> 8) & 0xFF), (byte) (data & 0xFF)
                };
                byte[] enc = (fastEnc != null) ? fastEnc.encrypt(pkt) : CryptoProtocol.encryptBytes(aesKey, pkt);
                ws.send(ByteString.of(enc));
            } catch (Exception ignored) {
            }
        });
    }

    private void sendEncrypted(JSONObject payload) {
        WebSocket ws = ctrlWs;
        if (ws == null || inputHandler == null) return;
        inputHandler.post(() -> {
            try {
                ws.send(CryptoProtocol.encryptJson(aesKey, payload).toString());
            } catch (Exception ignored) {
            }
        });
    }

    private void sendMouse(String type, float x, float y) {
        if ("MOUSE_MOVE".equals(type)) {
            queueMove(x, y);
        } else if ("MOUSE_DOWN".equals(type)) {
            sendUibcTcp(UIBC_DOWN, 0, 1, x, y, (short) 0);
        } else if ("MOUSE_UP".equals(type)) {
            sendUibcTcp(UIBC_UP, 0, 1, x, y, (short) 0);
        }
    }

    private void sendInputClick(String button, float x, float y, int count) {
        int btn = "right".equals(button) ? 1 : ("middle".equals(button) ? 2 : 0);
        sendUibcTcp(UIBC_CLICK, btn, count, x, y, (short) 0);
    }

    private void sendScroll(float dx, float dy) {
        sendUibcTcp(UIBC_SCROLL_V, 0, 1, cursorX, cursorY, (short) Math.round(dy));
    }

    private void sendKey(String key) {
        try {
            sendEncrypted(new JSONObject().put("type", "KEY_PRESS").put("key", key));
        } catch (Exception ignored) {
        }
    }

    private void sendHotkey(String... keys) {
        try {
            JSONArray arr = new JSONArray();
            for (String k : keys) arr.put(k);
            sendEncrypted(new JSONObject().put("type", "HOTKEY").put("keys", arr));
        } catch (Exception ignored) {
        }
    }

    private void openKeyboardDialog() {
        EditText input = new EditText(this);
        input.setHint("Type text to send to PC...");
        new AlertDialog.Builder(this)
                .setTitle("Send Text to PC")
                .setView(input)
                .setPositiveButton("Send", (d, w) -> {
                    String txt = input.getText().toString();
                    if (!txt.isEmpty()) {
                        try {
                            sendEncrypted(new JSONObject().put("type", "KEY_TYPE").put("text", txt));
                        } catch (Exception ignored) {
                        }
                    }
                })
                .setNegativeButton("Cancel", null)
                .show();
    }

    @Override
    protected void onDestroy() {
        running = false;
        main.removeCallbacksAndMessages(null);
        if (streamWs != null) streamWs.close(1000, "exit");
        if (ctrlWs != null) ctrlWs.close(1000, "exit");
        if (udpSocket != null) udpSocket.close();
        if (inputThread != null) inputThread.quitSafely();
        releaseDecoder();
        super.onDestroy();
    }
}
