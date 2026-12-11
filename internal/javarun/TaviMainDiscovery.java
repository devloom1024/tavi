import com.sun.source.tree.AnnotatedTypeTree;
import com.sun.source.tree.ArrayTypeTree;
import com.sun.source.tree.ClassTree;
import com.sun.source.tree.MethodTree;
import com.sun.source.tree.Tree;
import com.sun.source.util.JavacTask;
import java.io.File;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Paths;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import javax.lang.model.element.Modifier;
import javax.tools.DiagnosticCollector;
import javax.tools.JavaCompiler;
import javax.tools.JavaFileObject;
import javax.tools.StandardJavaFileManager;
import javax.tools.ToolProvider;

class TaviMainDiscovery {
    public static void main(String[] args) throws Exception {
        boolean sourceMode = args[0].equals("source");
        List<File> files = new ArrayList<>();
        for (String path : new String(System.in.readAllBytes(), StandardCharsets.UTF_8).split("\0")) {
            files.add(new File(path));
        }
        JavaCompiler compiler = ToolProvider.getSystemJavaCompiler();
        var diagnostics = new DiagnosticCollector<JavaFileObject>();
        var output = new PrintStream(System.out, false, StandardCharsets.UTF_8);
        try (StandardJavaFileManager manager = compiler.getStandardFileManager(diagnostics, null, null)) {
            // Parsing alone doesn't resolve imports or execute annotation processors.
            JavacTask task = (JavacTask) compiler.getTask(null, manager, diagnostics,
                Collections.singletonList("-proc:none"), null, manager.getJavaFileObjectsFromFiles(files));
            for (var unit : task.parse()) {
                var source = Paths.get(unit.getSourceFile().toUri());
                String file = source.getFileName().toString();
                String prefix = unit.getPackageName() == null ? "" : unit.getPackageName() + ".";
                for (Tree declaration : unit.getTypeDecls()) {
                    if (declaration instanceof ClassTree) {
                        visit((ClassTree) declaration, file.substring(0, file.length() - 5),
                            source.toString(), prefix, sourceMode, output);
                        if (sourceMode) {
                            break;
                        }
                    }
                }
            }
        }
        output.flush();
    }

    private static void visit(ClassTree type, String fileName, String path, String prefix,
                              boolean sourceMode, PrintStream output) {
        String simpleName = type.getSimpleName().toString();
        String name = prefix + (simpleName.isEmpty() ? fileName : simpleName);
        for (Tree member : type.getMembers()) {
            if (member instanceof MethodTree && isMain(type, (MethodTree) member)) {
                output.print(path + "\0" + name + "\0");
                break;
            }
        }
        if (!sourceMode) {
            for (Tree member : type.getMembers()) {
                if (member instanceof ClassTree) {
                    visit((ClassTree) member, fileName, path, name + "$", false, output);
                }
            }
        }
    }

    private static boolean isMain(ClassTree type, MethodTree method) {
        if (!method.getName().contentEquals("main") || method.getReturnType() == null
                || !method.getReturnType().toString().equals("void")) {
            return false;
        }
        var flags = method.getModifiers().getFlags();
        boolean takesArgs = method.getParameters().size() == 1
            && isStringArray(method.getParameters().get(0).getType());
        if (flags.contains(Modifier.PUBLIC) && flags.contains(Modifier.STATIC) && takesArgs) {
            return true;
        }
        if (Runtime.version().feature() < 25 || flags.contains(Modifier.PRIVATE)
                || (!takesArgs && !method.getParameters().isEmpty())) {
            return false;
        }
        return flags.contains(Modifier.STATIC) || hasNoArgConstructor(type);
    }

    private static boolean hasNoArgConstructor(ClassTree type) {
        if (type.getModifiers().getFlags().contains(Modifier.ABSTRACT)
                || type.getKind() == Tree.Kind.INTERFACE || type.getKind() == Tree.Kind.ENUM) {
            return false;
        }
        boolean hasConstructor = false;
        for (Tree member : type.getMembers()) {
            if (member instanceof MethodTree) {
                MethodTree method = (MethodTree) member;
                if (method.getReturnType() == null) {
                    hasConstructor = true;
                    if (method.getParameters().isEmpty()
                            && !method.getModifiers().getFlags().contains(Modifier.PRIVATE)) {
                        return true;
                    }
                }
            }
        }
        return !hasConstructor && !type.getKind().name().equals("RECORD");
    }

    private static boolean isStringArray(Tree type) {
        type = unannotated(type);
        if (!(type instanceof ArrayTypeTree)) {
            return false;
        }
        String element = unannotated(((ArrayTypeTree) type).getType()).toString();
        return element.equals("String") || element.equals("java.lang.String");
    }

    private static Tree unannotated(Tree type) {
        while (type instanceof AnnotatedTypeTree) {
            type = ((AnnotatedTypeTree) type).getUnderlyingType();
        }
        return type;
    }
}
