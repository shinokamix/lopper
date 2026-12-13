import js from "@eslint/js";
import { defineConfig, globalIgnores } from "eslint/config";
import astro from "eslint-plugin-astro";
import { createNodeResolver, importX } from "eslint-plugin-import-x";
import tseslint from "typescript-eslint";

export default defineConfig([
  globalIgnores(["dist/", ".astro/"]),
  { linterOptions: { noInlineConfig: true } },
  js.configs.recommended,
  {
    files: ["**/*.astro", "**/*.ts"],
    extends: [tseslint.configs.recommended],
  },
  {
    files: ["**/*.ts"],
    ignores: ["**/*.astro/*.ts"],
    extends: [tseslint.configs.recommendedTypeCheckedOnly],
    languageOptions: {
      parserOptions: {
        projectService: true,
        tsconfigRootDir: import.meta.dirname,
      },
    },
  },
  astro.configs.recommended,
  {
    files: ["**/*.astro"],
    rules: {
      ...tseslint.configs.eslintRecommended.rules,
      "astro/no-set-html-directive": "error",
    },
  },
  {
    plugins: { "import-x": importX },
    // Symlinks stay as they are, so a workspace package resolves inside the
    // site's node_modules and passes, while a path into its folder fails.
    settings: {
      "import-x/resolver-next": [createNodeResolver({ symlinks: false })],
    },
    rules: {
      "import-x/no-duplicates": "error",
      "import-x/no-self-import": "error",
      "import-x/no-relative-packages": "error",
      "import-x/no-restricted-paths": [
        "error",
        {
          basePath: import.meta.dirname,
          zones: [
            {
              target: ".",
              from: "../..",
              except: ["apps/site"],
              message: "Import another project through its package.",
            },
          ],
        },
      ],
      // no-restricted-paths skips an import that does not resolve.
      "import-x/no-unresolved": "error",
    },
  },
]);
