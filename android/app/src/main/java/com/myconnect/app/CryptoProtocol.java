package com.myconnect.app;

import android.content.Context;
import android.content.SharedPreferences;
import android.os.Build;
import android.util.Base64;

import org.bouncycastle.crypto.AsymmetricCipherKeyPair;
import org.bouncycastle.crypto.agreement.X25519Agreement;
import org.bouncycastle.crypto.digests.SHA256Digest;
import org.bouncycastle.crypto.generators.Ed25519KeyPairGenerator;
import org.bouncycastle.crypto.generators.HKDFBytesGenerator;
import org.bouncycastle.crypto.generators.X25519KeyPairGenerator;
import org.bouncycastle.crypto.params.Ed25519KeyGenerationParameters;
import org.bouncycastle.crypto.params.Ed25519PrivateKeyParameters;
import org.bouncycastle.crypto.params.Ed25519PublicKeyParameters;
import org.bouncycastle.crypto.params.HKDFParameters;
import org.bouncycastle.crypto.params.X25519KeyGenerationParameters;
import org.bouncycastle.crypto.params.X25519PrivateKeyParameters;
import org.bouncycastle.crypto.params.X25519PublicKeyParameters;
import org.json.JSONObject;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.SecureRandom;
import java.util.Locale;

import javax.crypto.Cipher;
import javax.crypto.Mac;
import javax.crypto.spec.GCMParameterSpec;
import javax.crypto.spec.SecretKeySpec;

/**
 * Clean-room pairing and session cryptography matching desktop/crypto_protocol.py byte-for-byte.
 */
public final class CryptoProtocol {
    public static final String PREFS = "myconnect_prefs";
    private static final byte[] AAD = "myconnect-v1".getBytes(StandardCharsets.UTF_8);
    private static final SecureRandom RNG = new SecureRandom();

    public static String b64e(byte[] raw) {
        return Base64.encodeToString(raw, Base64.URL_SAFE | Base64.NO_WRAP | Base64.NO_PADDING);
    }

    public static byte[] b64d(String text) {
        return Base64.decode(text, Base64.URL_SAFE | Base64.NO_WRAP | Base64.NO_PADDING);
    }

    public static final class Identity {
        public final String deviceId;
        public final String deviceName;
        public final byte[] ed25519Priv;
        public final byte[] ed25519Pub;

        public Identity(String deviceId, String deviceName, byte[] ed25519Priv, byte[] ed25519Pub) {
            this.deviceId = deviceId;
            this.deviceName = deviceName;
            this.ed25519Priv = ed25519Priv;
            this.ed25519Pub = ed25519Pub;
        }
    }

    public static Identity loadOrCreateIdentity(Context ctx) {
        SharedPreferences sp = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        String id = sp.getString("my_device_id", null);
        String priv = sp.getString("my_ed_priv", null);
        String pub = sp.getString("my_ed_pub", null);
        String name = Build.MANUFACTURER + " " + Build.MODEL;
        if (id != null && priv != null && pub != null) {
            return new Identity(id, name, b64d(priv), b64d(pub));
        }
        Ed25519KeyPairGenerator gen = new Ed25519KeyPairGenerator();
        gen.init(new Ed25519KeyGenerationParameters(RNG));
        AsymmetricCipherKeyPair kp = gen.generateKeyPair();
        byte[] privBytes = ((Ed25519PrivateKeyParameters) kp.getPrivate()).getEncoded();
        byte[] pubBytes = ((Ed25519PublicKeyParameters) kp.getPublic()).getEncoded();
        byte[] rnd = new byte[4];
        RNG.nextBytes(rnd);
        StringBuilder hex = new StringBuilder("mob-");
        for (byte b : rnd) hex.append(String.format(Locale.US, "%02x", b));
        id = hex.toString();
        sp.edit()
                .putString("my_device_id", id)
                .putString("my_ed_priv", b64e(privBytes))
                .putString("my_ed_pub", b64e(pubBytes))
                .apply();
        return new Identity(id, name, privBytes, pubBytes);
    }

    public static AsymmetricCipherKeyPair generateEphemeralX25519() {
        X25519KeyPairGenerator gen = new X25519KeyPairGenerator();
        gen.init(new X25519KeyGenerationParameters(RNG));
        return gen.generateKeyPair();
    }

    public static byte[] x25519Exchange(X25519PrivateKeyParameters priv, byte[] peerPubRaw) {
        X25519PublicKeyParameters pub = new X25519PublicKeyParameters(peerPubRaw, 0);
        X25519Agreement agreement = new X25519Agreement();
        agreement.init(priv);
        byte[] shared = new byte[agreement.getAgreementSize()];
        agreement.calculateAgreement(pub, shared, 0);
        return shared;
    }

    public static final class SessionMaterial {
        public final byte[] aesKey;
        public final String confirmCode;

        public SessionMaterial(byte[] aesKey, String confirmCode) {
            this.aesKey = aesKey;
            this.confirmCode = confirmCode;
        }
    }

    public static SessionMaterial deriveSessionKey(
            byte[] sharedSecret,
            byte[] pairSecret,
            String desktopId,
            String mobileId
    ) throws Exception {
        MessageDigest sha = MessageDigest.getInstance("SHA-256");
        sha.update("myconnect-v1|".getBytes(StandardCharsets.UTF_8));
        sha.update(pairSecret);
        byte[] salt = sha.digest();

        byte[] info = ("session|" + desktopId + "|" + mobileId).getBytes(StandardCharsets.UTF_8);
        HKDFBytesGenerator hkdf = new HKDFBytesGenerator(new SHA256Digest());
        hkdf.init(new HKDFParameters(sharedSecret, salt, info));
        byte[] out = new byte[36];
        hkdf.generateBytes(out, 0, out.length);

        byte[] aesKey = new byte[32];
        System.arraycopy(out, 0, aesKey, 0, 32);
        long codeVal = ((out[32] & 0xFFL) << 24)
                | ((out[33] & 0xFFL) << 16)
                | ((out[34] & 0xFFL) << 8)
                | (out[35] & 0xFFL);
        String code = String.format(Locale.US, "%06d", codeVal % 1_000_000L);
        return new SessionMaterial(aesKey, code);
    }

    public static String hmacProof(byte[] pairSecret, String pairId) throws Exception {
        Mac mac = Mac.getInstance("HmacSHA256");
        mac.init(new SecretKeySpec(pairSecret, "HmacSHA256"));
        return b64e(mac.doFinal(pairId.getBytes(StandardCharsets.UTF_8)));
    }

    public static JSONObject encryptJson(byte[] key, JSONObject payload) throws Exception {
        byte[] nonce = new byte[12];
        RNG.nextBytes(nonce);
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.ENCRYPT_MODE, new SecretKeySpec(key, "AES"), new GCMParameterSpec(128, nonce));
        cipher.updateAAD(AAD);
        byte[] ct = cipher.doFinal(payload.toString().getBytes(StandardCharsets.UTF_8));
        JSONObject env = new JSONObject();
        env.put("n", b64e(nonce));
        env.put("c", b64e(ct));
        return env;
    }

    public static JSONObject decryptJson(byte[] key, JSONObject envelope) throws Exception {
        byte[] nonce = b64d(envelope.getString("n"));
        byte[] ct = b64d(envelope.getString("c"));
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.DECRYPT_MODE, new SecretKeySpec(key, "AES"), new GCMParameterSpec(128, nonce));
        cipher.updateAAD(AAD);
        byte[] pt = cipher.doFinal(ct);
        return new JSONObject(new String(pt, StandardCharsets.UTF_8));
    }

    public static byte[] encryptBytes(byte[] key, byte[] plaintext) throws Exception {
        byte[] nonce = new byte[12];
        RNG.nextBytes(nonce);
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.ENCRYPT_MODE, new SecretKeySpec(key, "AES"), new GCMParameterSpec(128, nonce));
        cipher.updateAAD(AAD);
        byte[] ct = cipher.doFinal(plaintext);
        byte[] out = new byte[12 + ct.length];
        System.arraycopy(nonce, 0, out, 0, 12);
        System.arraycopy(ct, 0, out, 12, ct.length);
        return out;
    }

    /**
     * Reusable single-thread AES-256-GCM encryptor for zero-allocation 60-120Hz UIBC input packets.
     */
    public static final class FastEncryptor {
        private final SecretKeySpec keySpec;
        private final Cipher cipher;
        private final byte[] nonce = new byte[12];

        public FastEncryptor(byte[] key) throws Exception {
            this.keySpec = new SecretKeySpec(key, "AES");
            this.cipher = Cipher.getInstance("AES/GCM/NoPadding");
        }

        public byte[] encrypt(byte[] plaintext) throws Exception {
            RNG.nextBytes(nonce);
            cipher.init(Cipher.ENCRYPT_MODE, keySpec, new GCMParameterSpec(128, nonce));
            cipher.updateAAD(AAD);
            byte[] ct = cipher.doFinal(plaintext);
            byte[] out = new byte[12 + ct.length];
            System.arraycopy(nonce, 0, out, 0, 12);
            System.arraycopy(ct, 0, out, 12, ct.length);
            return out;
        }

        public byte[] encryptUdp(byte[] keyTag4, byte[] plaintext) throws Exception {
            byte[] inner = encrypt(plaintext);
            byte[] out = new byte[4 + inner.length];
            System.arraycopy(keyTag4, 0, out, 0, 4);
            System.arraycopy(inner, 0, out, 4, inner.length);
            return out;
        }
    }

    private CryptoProtocol() {}
}
