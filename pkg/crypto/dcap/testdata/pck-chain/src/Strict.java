import java.io.ByteArrayInputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.security.cert.*;
import java.util.*;
import org.bouncycastle.asn1.ASN1Encoding;
import org.bouncycastle.asn1.x509.Certificate;
import org.bouncycastle.asn1.x509.TBSCertificate;

public class Strict {
    static final String BEGIN = "-----BEGIN CERTIFICATE-----\n";
    static final String END = "\n-----END CERTIFICATE-----\n";
    static final Base64.Encoder ENC = Base64.getMimeEncoder(64, new byte[] {10});
    static CertificateFactory cf;
    static X509Certificate[] out = new X509Certificate[3];
    static int pos;

    static String read(String pem, int offset, int idx) throws Exception {
        if (!pem.startsWith(BEGIN, offset)) return "begin";
        int start = offset + BEGIN.length();
        int end = pem.indexOf(END, start);
        if (!(end > start)) return "end";
        String body = pem.substring(start, end);
        byte[] der = Base64.getDecoder().decode(body.replace("\n", ""));
        if (!(der.length <= 4096 && ENC.encodeToString(der).equals(body))) return "base64";
        ByteArrayInputStream in = new ByteArrayInputStream(der);
        X509Certificate c = (X509Certificate) cf.generateCertificate(in);
        if (!(in.available() == 0 && Arrays.equals(c.getEncoded(), der))) return "der";
        if (!canon(der)) return "canon";
        out[idx] = c;
        pos = end + END.length();
        return null;
    }

    static boolean canon(byte[] bytes) throws Exception {
        Certificate cert = Certificate.getInstance(bytes);
        TBSCertificate tbs = cert.getTBSCertificate();
        TBSCertificate rebuilt = new TBSCertificate(tbs.getVersion(), tbs.getSerialNumber(), tbs.getSignature(), tbs.getIssuer(),
            tbs.getValidity(), tbs.getSubject(), tbs.getSubjectPublicKeyInfo(), tbs.getIssuerUniqueId(), tbs.getSubjectUniqueId(), tbs.getExtensions());
        return Arrays.equals(bytes, new Certificate(rebuilt, cert.getSignatureAlgorithm(), cert.getSignature()).getEncoded(ASN1Encoding.DER));
    }

    static boolean im(X509Certificate c, X509Certificate p) {
        return Arrays.equals(c.getIssuerX500Principal().getEncoded(), p.getSubjectX500Principal().getEncoded());
    }

    static String parse(byte[] bytes) {
        try {
            String pem = new String(bytes, StandardCharsets.US_ASCII);
            pos = 0;
            for (int i = 0; i < 3; i++) {
                String e = read(pem, pos, i);
                if (e != null) return "reject";
            }
            if (pos != pem.length()) return "reject";
            X509Certificate leaf = out[0], issuer = out[1], root = out[2];
            boolean ok = leaf.getBasicConstraints() == -1 && issuer.getBasicConstraints() >= 0 && root.getBasicConstraints() >= 0
                && im(leaf, issuer) && im(issuer, root) && im(root, root) && !issuer.equals(root);
            return ok ? "accept" : "reject";
        } catch (Exception e) {
            return "reject";
        }
    }

    public static void main(String[] a) throws Exception {
        java.security.Security.addProvider(org.conscrypt.Conscrypt.newProvider());
        cf = CertificateFactory.getInstance("X.509");
        List<Path> files = new ArrayList<>();
        try (DirectoryStream<Path> ds = Files.newDirectoryStream(Paths.get(a[0]))) { for (Path p : ds) files.add(p); }
        Collections.sort(files);
        for (Path p : files) System.out.println(p.getFileName() + "\t" + parse(Files.readAllBytes(p)));
    }
}
