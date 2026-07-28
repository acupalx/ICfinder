document.addEventListener("DOMContentLoaded", function () {
  const searchBox = document.getElementById("search-box");
  const overlay = document.getElementById("overlay");
  const hint = document.getElementById("hint");
  const results = document.getElementById("results");
  const checkBtn = document.getElementById("check-cart");
  const clearBtn = document.getElementById("clear-cart");
  const cartOutput = document.getElementById("cart-output");
  const shopsPanel = document.getElementById("shops-filter");
  const cartTotalBar = document.getElementById("cart-total-bar");
  const cartTotalValue = document.getElementById("cart-total-value");
  const cartTotalNote = document.getElementById("cart-total-note");

  let searchTimer = null;

  // ─── Shops filter ────────────────────────────────────────────────────────
  const SHOPS_SEL_KEY = "shops_selected";

  function getSelectedShops() {
    try {
      return JSON.parse(localStorage.getItem(SHOPS_SEL_KEY)) || [];
    } catch {
      return [];
    }
  }

  function saveSelectedShops(names) {
    localStorage.setItem(SHOPS_SEL_KEY, JSON.stringify(names));
  }

  function initShops() {
    if (!shopsPanel) return;
    const selected = getSelectedShops();
    shopsPanel.querySelectorAll("input[type=checkbox]").forEach((cb) => {
      cb.checked = selected.includes(cb.value);
      cb.addEventListener("change", () => {
        let sel = getSelectedShops();
        if (cb.checked) {
          if (!sel.includes(cb.value)) sel.push(cb.value);
        } else {
          sel = sel.filter((v) => v !== cb.value);
        }
        saveSelectedShops(sel);
      });
    });
  }

  initShops();

  // ─── Shared product list renderer ────────────────────────────────────────
  // Used by both search and catalog. Renders into #results.
  function renderProductsList(products, contextHtml) {
    results.innerHTML = "";

    if (contextHtml) {
      const ctx = document.createElement("div");
      ctx.className = "catalog-context";
      ctx.innerHTML = contextHtml;
      results.appendChild(ctx);
    }

    if (!products || products.length === 0) {
      const empty = document.createElement("p");
      empty.textContent = "Нічого не знайдено";
      results.appendChild(empty);
      return;
    }

    products.forEach((p) => {
      const productUrl = `/product/${encodeURIComponent(p.name)}`;
      const fullyOOS = p.priceMin == null;
      const priceDisplay = fullyOOS
        ? `<span class="oos-label">Немає в наявності</span>`
        : p.priceMin === p.priceMax
          ? `${p.priceMin} грн`
          : `Від ${p.priceMin}₴ до ${p.priceMax}₴`;

      const card = document.createElement("div");
      card.classList.add("card");
      if (fullyOOS) card.classList.add("card-oos");
      card.innerHTML = `
        <a href="${productUrl}">
          <img src="${p.img}" alt="${p.name}" title="Переглянути ${p.name}">
        </a>
        <h4>${p.name}</h4>
        <p class="price">${priceDisplay}</p>
        <button class="add-to-cart"
          ${fullyOOS ? "disabled" : ""}
          data-id="${p.id}"
          data-name="${p.name}"
          data-img="${p.img}"
          data-price-min="${p.priceMin ?? ""}"
          data-price-max="${p.priceMax ?? ""}">
          ${fullyOOS ? "Немає в наявності" : "Додати в список"}
        </button>
      `;
      results.appendChild(card);
    });
  }

  // ─── Search ──────────────────────────────────────────────────────────────
  async function doSearch(query) {
    try {
      const selectedShops = getSelectedShops();
      let url = `/search?q=${encodeURIComponent(query)}`;
      if (selectedShops.length > 0) {
        url += `&shops=${selectedShops.join(",")}`;
      }

      const res = await fetch(url);
      const data = await res.json();
      renderProductsList(data.products, null);
    } catch (err) {
      console.error("Search fetch failed", err);
      results.innerHTML = "<p>Помилка при завантаженні даних</p>";
    }
  }

  searchBox.addEventListener("input", function () {
    const query = searchBox.value.trim();
    if (query === "") {
      hint.style.display = "block";
      results.innerHTML = "";
      overlay.style.display = "none";
      if (searchTimer) clearTimeout(searchTimer);
      return;
    }
    if (searchTimer) clearTimeout(searchTimer);
    searchTimer = setTimeout(() => {
      hint.style.display = "none";
      overlay.style.display = "flex";
      doSearch(query);
    }, 500);
  });

  searchBox.addEventListener("focus", () => {
    if (searchBox.value.trim() !== "") {
      overlay.style.display = "flex";
    }
  });

  overlay.addEventListener("click", function (e) {
    if (e.target === overlay) {
      overlay.style.display = "none";
      searchBox.blur();
    }
  });

  // ─── Shop Switcher ───────────────────────────────────────────────────────
  async function fetchVariants(unifiedName) {
    const res = await fetch(`/api/variants/${encodeURIComponent(unifiedName)}`);
    if (!res.ok) throw new Error("Failed to fetch variants");
    return res.json(); // { variants: [{id, name, img, oldprice, newprice, shopicon}] }
  }

  function closeAllPickers() {
    document
      .querySelectorAll(".shop-picker-popup")
      .forEach((el) => el.remove());
    document
      .querySelectorAll(".shop-picker-btn.active")
      .forEach((btn) => btn.classList.remove("active"));
  }

  async function showShopPicker(btn, cartItem) {
    if (btn.classList.contains("active")) {
      closeAllPickers();
      return;
    }
    closeAllPickers();
    btn.classList.add("active");

    const popup = document.createElement("div");
    popup.className = "shop-picker-popup";
    popup.innerHTML = `<div class="shop-picker-loading">Завантаження...</div>`;
    document.body.appendChild(popup);
    positionPopup(popup, btn);

    try {
      const data = await fetchVariants(cartItem.name);
      const variants = data.variants || [];

      if (variants.length === 0) {
        popup.innerHTML = `<p class="shop-picker-empty">Варіанти не знайдені</p>`;
        return;
      }

      popup.innerHTML = `
        <div class="shop-picker-header">
          <span>Обрати магазин</span>
          <button class="shop-picker-close">✕</button>
        </div>
        <div class="shop-picker-list">
          ${variants
            .map(
              (v) => {
                const outOfStock = v.inStock === false || v.newprice == null;
                const priceLine = outOfStock
                  ? `<span class="shop-variant-price" style="color:#c0392b;">Немає в наявності</span>`
                  : `<span class="shop-variant-price">${v.oldprice ? `<s>${v.oldprice}₴</s> ` : ""}${v.newprice}₴</span>`;
                return `
            <button class="shop-variant-row ${v.id === cartItem.variantId ? "selected" : ""}${outOfStock ? " disabled-row" : ""}"
              ${outOfStock ? "disabled" : ""}
              data-variant-id="${v.id}"
              data-variant-name="${v.name}"
              data-variant-img="${v.img}"
              data-variant-newprice="${v.newprice ?? ""}"
              data-variant-oldprice="${v.oldprice ?? ""}"
              data-variant-instock="${!outOfStock}"
              data-variant-shopicon="${v.shopicon}">
              <img class="shop-variant-icon" src="${v.shopicon}" alt="shop"
                   onerror="this.style.display='none'" />
              <div class="shop-variant-info">
                <span class="shop-variant-name">${v.name}</span>
                ${priceLine}
              </div>
              ${v.id === cartItem.variantId ? '<span class="shop-variant-check">✓</span>' : ""}
            </button>
          `;
              }
            )
            .join("")}
        </div>
      `;

      popup
        .querySelector(".shop-picker-close")
        .addEventListener("click", closeAllPickers);

      popup.querySelectorAll(".shop-variant-row").forEach((row) => {
        row.addEventListener("click", () => {
          if (row.disabled) return;
          let cart = JSON.parse(localStorage.getItem("cart")) || [];
          const item = cart.find((i) => i.id === cartItem.id);
          if (item) {
            item.variantId = parseInt(row.dataset.variantId);
            item.img = row.dataset.variantImg;
            item.shopicon = row.dataset.variantShopicon;
            item.newprice = row.dataset.variantNewprice
              ? parseFloat(row.dataset.variantNewprice)
              : null;
            item.oldprice = row.dataset.variantOldprice
              ? parseFloat(row.dataset.variantOldprice)
              : null;
            item.inStock = row.dataset.variantInstock === "true";
            localStorage.setItem("cart", JSON.stringify(cart));
          }
          closeAllPickers();
          renderCart();
        });
      });
    } catch (err) {
      popup.innerHTML = `<p class="shop-picker-error">Помилка завантаження</p>`;
      console.error(err);
    }
  }

  function positionPopup(popup, anchor) {
    const rect = anchor.getBoundingClientRect();
    const scrollY = window.scrollY || document.documentElement.scrollTop;
    popup.style.position = "absolute";
    popup.style.top = `${rect.bottom + scrollY + 6}px`;
    popup.style.left = `${Math.max(8, rect.left - 160)}px`;
    popup.style.zIndex = "9999";
  }

  document.addEventListener("click", (e) => {
    if (
      !e.target.closest(".shop-picker-popup") &&
      !e.target.closest(".shop-picker-btn")
    ) {
      closeAllPickers();
    }
  });

  // ─── Cart ────────────────────────────────────────────────────────────────
  document.addEventListener("click", function (e) {
    if (e.target.classList.contains("add-to-cart")) {
      const productId = e.target.dataset.id;
      const productName = e.target.dataset.name;
      const productImg = e.target.dataset.img;
      const priceMin = e.target.dataset.priceMin;
      const priceMax = e.target.dataset.priceMax;

      let cart = JSON.parse(localStorage.getItem("cart")) || [];
      const existing = cart.find((item) => item.id === productId);
      if (existing) {
        existing.qty += 1;
      } else {
        cart.push({
          id: productId,
          name: productName,
          qty: 1,
          img: productImg,
          priceMin,
          priceMax,
          shopicon: null,
          variantId: null,
          newprice: null,
          oldprice: null,
        });
      }

      localStorage.setItem("cart", JSON.stringify(cart));
      if (cartOutput.style.display === "grid") renderCart();
      e.target.textContent = "Добавлено!";
      setTimeout(() => (e.target.textContent = "Додати в список"), 800);
    }

    if (e.target.classList.contains("cart-remove")) {
      const id = e.target.dataset.id;
      let cart = JSON.parse(localStorage.getItem("cart")) || [];
      cart = cart.filter((item) => item.id !== id);
      localStorage.setItem("cart", JSON.stringify(cart));
      renderCart();
    }

    if (e.target.classList.contains("cart-qty")) {
      const id = e.target.dataset.id;
      const delta = parseInt(e.target.dataset.delta);
      let cart = JSON.parse(localStorage.getItem("cart")) || [];
      const item = cart.find((i) => i.id === id);
      if (item) {
        item.qty = Math.max(1, item.qty + delta);
        localStorage.setItem("cart", JSON.stringify(cart));
        renderCart();
      }
    }

    if (e.target.closest(".shop-picker-btn")) {
      e.stopPropagation();
      const btn = e.target.closest(".shop-picker-btn");
      const id = btn.dataset.id;
      const cart = JSON.parse(localStorage.getItem("cart")) || [];
      const cartItem = cart.find((i) => i.id === id);
      if (cartItem) showShopPicker(btn, cartItem);
    }
  });

  // ─── Total price ─────────────────────────────────────────────────────────
  function renderTotal(cart) {
    if (!cartTotalBar) return;

    if (cart.length === 0) {
      cartTotalBar.style.display = "none";
      return;
    }

    let total = 0;
    let missingShop = false;
    let oosCount = 0;

    cart.forEach((item) => {
      const qty = item.qty || 1;
      if (item.newprice != null) {
        // Shop chosen — use exact price
        total += item.newprice * qty;
      } else if (item.inStock === false || item.priceMin == null) {
        // OOS — нічого не додаємо
        oosCount++;
      } else {
        // No shop chosen — use priceMin as lower bound
        const price = parseFloat(item.priceMin) || 0;
        total += price * qty;
        missingShop = true;
      }
    });

    cartTotalValue.textContent = `${total.toFixed(2)} ₴`;
    let note = "";
    if (missingShop) {
      note = "* Для товарів без обраного магазину використано мінімальну ціну. Оберіть магазин для точної суми.";
    }
    if (oosCount > 0) {
      note += (note ? " " : "") + `* ${oosCount} товар(ів) немає в наявності — не враховано в загальній сумі.`;
    }
    cartTotalNote.textContent = note;

    cartTotalBar.style.display = "block";
  }

  function renderCart() {
    const cart = JSON.parse(localStorage.getItem("cart")) || [];
    cartOutput.innerHTML = "";

    if (cart.length === 0) {
      cartOutput.innerHTML = "<p class='cart-empty'>Кошик порожній</p>";
      renderTotal([]);
      return;
    }

    cart.forEach((item) => {
      let priceDisplay;
      if (item.newprice != null) {
        // Магазин вибраний → точна ціна
        priceDisplay = item.oldprice
          ? `<s>${item.oldprice}₴</s> ${item.newprice}₴`
          : `${item.newprice}₴`;
      } else if (item.inStock === false) {
        // Користувач вибрав магазин у якому товар out-of-stock
        priceDisplay = `<span class="oos-label">Немає в наявності</span>`;
      } else if (item.priceMin == null) {
        // Магазин не вибраний, всі варіанти OOS у всіх магазинах
        priceDisplay = `<span class="oos-label">Немає в наявності</span>`;
      } else {
        priceDisplay =
          item.priceMin === item.priceMax
            ? `${item.priceMin} грн`
            : `Від ${item.priceMin}₴ до ${item.priceMax}₴`;
      }

      const shopIconHtml = item.shopicon
        ? `<img class="cart-shop-icon" src="${item.shopicon}" alt="shop icon" />`
        : `<span class="cart-shop-icon-placeholder">🏪</span>`;

      const card = document.createElement("div");
      card.classList.add("cart-card");
      card.innerHTML = `
        <a href="/product/${encodeURIComponent(item.name)}">
          <img src="${item.img || "/static/placeholder.png"}" alt="${item.name}" />
        </a>
        <div class="cart-card-body">
          <div class="cart-card-top">
            <h4>${item.name}</h4>
            <button class="shop-picker-btn" data-id="${item.id}" title="Обрати магазин">
              ${shopIconHtml}
              <span class="shop-picker-label">${item.shopicon ? "Змінити" : "Обрати магазин"}</span>
            </button>
          </div>
          <p class="price">${priceDisplay}</p>
          <div class="cart-qty-row">
            <button class="cart-qty" data-id="${item.id}" data-delta="-1">−</button>
            <span>${item.qty}</span>
            <button class="cart-qty" data-id="${item.id}" data-delta="1">+</button>
          </div>
          <button class="cart-remove" data-id="${item.id}">Видалити</button>
        </div>
      `;
      cartOutput.appendChild(card);
    });

    renderTotal(cart);
  }

  checkBtn.addEventListener("click", () => {
    const isVisible = cartOutput.style.display === "grid";
    if (isVisible) {
      cartOutput.style.display = "none";
      if (cartTotalBar) cartTotalBar.style.display = "none";
    } else {
      cartOutput.style.display = "grid";
      renderCart();
    }
  });

  clearBtn.addEventListener("click", () => {
    localStorage.removeItem("cart");
    cartOutput.innerHTML = "";
    cartOutput.style.display = "none";
    if (cartTotalBar) cartTotalBar.style.display = "none";
  });

  // ─── Expose helpers for priceComparison.js ───────────────────────────────
  window.cartHelpers = {
    getSelectedShops,
    renderCart,
  };

  // ─── Catalog drawer (expandable tree) ─────────────────────────────────────
  const catalogToggle    = document.getElementById("catalog-toggle");
  const catalogSidebar   = document.getElementById("catalog-sidebar");
  const catalogClose     = document.getElementById("catalog-sidebar-close");
  const catalogList      = document.getElementById("catalog-list");
  const catalogBackdrop  = document.getElementById("catalog-backdrop");

  let catalogLoaded = false;

  function openCatalog() {
    if (!catalogSidebar) return;
    catalogSidebar.classList.add("open");
    catalogSidebar.setAttribute("aria-hidden", "false");
    catalogBackdrop.classList.add("open");
    catalogBackdrop.hidden = false;
    if (!catalogLoaded) loadCatalogTree();
  }

  function closeCatalog() {
    if (!catalogSidebar) return;
    catalogSidebar.classList.remove("open");
    catalogSidebar.setAttribute("aria-hidden", "true");
    catalogBackdrop.classList.remove("open");
    setTimeout(() => { catalogBackdrop.hidden = true; }, 240);
  }

  async function loadCatalogTree() {
    catalogList.innerHTML = `<li class="catalog-loading">Завантаження…</li>`;
    try {
      const res = await fetch("/api/categories");
      if (!res.ok) throw new Error("HTTP " + res.status);
      const data = await res.json();
      catalogLoaded = true;
      catalogList.innerHTML = "";
      renderTree(data.categories || [], catalogList, 0);
    } catch (err) {
      console.error("Catalog tree fetch failed", err);
      catalogList.innerHTML = `<li class="empty">Не вдалося завантажити каталог</li>`;
    }
  }

  function renderTree(nodes, container, depth) {
    nodes.forEach((node) => {
      const hasChildren = node.children && node.children.length > 0;
      const li = document.createElement("li");
      li.className = "cat-tree-item";
      li.style.paddingLeft = (20 + depth * 16) + "px";
      if (node.count === 0) li.classList.add("empty");

      const row = document.createElement("div");
      row.className = "cat-tree-row";

      if (hasChildren) {
        const toggle = document.createElement("span");
        toggle.className = "cat-tree-toggle";
        toggle.textContent = ">";
        row.appendChild(toggle);
      } else {
        const spacer = document.createElement("span");
        spacer.className = "cat-tree-spacer";
        row.appendChild(spacer);
      }

      const nameSpan = document.createElement("span");
      nameSpan.className = "cat-name";
      nameSpan.textContent = node.name;
      row.appendChild(nameSpan);

      const countSpan = document.createElement("span");
      countSpan.className = "cat-count";
      countSpan.textContent = node.count;
      row.appendChild(countSpan);

      li.appendChild(row);
      container.appendChild(li);

      let childrenUl = null;
      if (hasChildren) {
        childrenUl = document.createElement("ul");
        childrenUl.className = "cat-tree-children";
        childrenUl.style.display = "none";
        renderTree(node.children, childrenUl, depth + 1);
        container.appendChild(childrenUl);
      }

      if (hasChildren && childrenUl) {
        const toggle = row.querySelector(".cat-tree-toggle");
        toggle.addEventListener("click", (e) => {
          e.stopPropagation();
          const isOpen = childrenUl.style.display !== "none";
          childrenUl.style.display = isOpen ? "none" : "block";
          toggle.textContent = isOpen ? ">" : "v";
          toggle.classList.toggle("open", !isOpen);
        });
      }

      nameSpan.addEventListener("click", (e) => {
        e.stopPropagation();
        if (node.count > 0) {
          loadCatalogProducts(node.path, node.name);
        }
      });
      countSpan.addEventListener("click", (e) => {
        e.stopPropagation();
        if (node.count > 0) {
          loadCatalogProducts(node.path, node.name);
        }
      });
    });
  }

  async function loadCatalogProducts(path, displayName) {
    overlay.style.display = "flex";
    if (hint) hint.style.display = "none";
    if (searchBox) searchBox.value = "";
    results.innerHTML = `<p>Завантаження…</p>`;

    try {
      const selectedShops = getSelectedShops();
      let url = `/api/catalog?path=${encodeURIComponent(path)}`;
      if (selectedShops.length > 0) {
        url += `&shops=${encodeURIComponent(selectedShops.join(","))}`;
      }
      const res = await fetch(url);
      if (!res.ok) throw new Error("HTTP " + res.status);
      const data = await res.json();
      const ctx = `Категорія: <strong>${displayName}</strong> · ${(data.products || []).length} товарів`;
      renderProductsList(data.products, ctx);
    } catch (err) {
      console.error("Catalog products fetch failed", err);
      results.innerHTML = `<p>Помилка при завантаженні категорії</p>`;
    }
  }

  if (catalogToggle) catalogToggle.addEventListener("click", openCatalog);
  if (catalogClose) catalogClose.addEventListener("click", closeCatalog);
  if (catalogBackdrop) catalogBackdrop.addEventListener("click", closeCatalog);
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && catalogSidebar && catalogSidebar.classList.contains("open")) {
      closeCatalog();
    }
  });
});
