document.addEventListener("DOMContentLoaded", function () {
  const searchInput = document.getElementById("search-input");
  const searchForm = document.getElementById("search-form");
  const productGrid = document.getElementById("product-grid");
  const productsTitle = document.getElementById("products-title");
  const productsCount = document.getElementById("products-count");
  const cartToggle = document.getElementById("cart-toggle");
  const cartBadge = document.getElementById("cart-badge");
  const clearBtn = document.getElementById("clear-cart");
  const cartGrid = document.getElementById("cart-grid");
  const cartTotalBar = document.getElementById("cart-total-bar");
  const cartTotalValue = document.getElementById("cart-total-value");
  const cartTotalNote = document.getElementById("cart-total-note");
  const menuToggle = document.getElementById("menu-toggle");
  const sidebar = document.getElementById("sidebar");
  const sidebarBackdrop = document.getElementById("sidebar-backdrop");
  const shopsPanel = document.getElementById("shops-filter");

  const views = {
    welcome: document.getElementById("welcome-view"),
    products: document.getElementById("products-view"),
    cart: document.getElementById("cart-view"),
  };
  let currentView = "welcome";
  let previousView = "welcome";
  let searchTimer = null;
  let activeCatPath = null;

  function showView(name) {
    if (currentView !== name) previousView = currentView;
    currentView = name;
    Object.entries(views).forEach(([key, el]) => {
      el.style.display = key === name ? "" : "none";
    });
  }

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
    shopsPanel.querySelectorAll('input[type="checkbox"]').forEach((cb) => {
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

  // ─── Cart badge ──────────────────────────────────────────────────────────
  function updateCartBadge() {
    const cart = JSON.parse(localStorage.getItem("cart")) || [];
    const total = cart.reduce((s, i) => s + (i.qty || 1), 0);
    if (total > 0) {
      cartBadge.textContent = total > 99 ? "99+" : total;
      cartBadge.classList.add("visible");
    } else {
      cartBadge.classList.remove("visible");
    }
  }

  updateCartBadge();

  // ─── Product card renderer ───────────────────────────────────────────────
  function renderProductCard(p) {
    const productUrl = `/product/${encodeURIComponent(p.name)}`;
    const fullyOOS = p.priceMin == null;
    const priceHTML = fullyOOS
      ? `<div class="product-card-oos">Немає в наявності</div>`
      : p.priceMin === p.priceMax
        ? `<div class="product-card-price">${p.priceMin} ₴</div>`
        : `<div class="product-card-price">${p.priceMin} – ${p.priceMax} ₴</div>`;

    const card = document.createElement("div");
    card.className = "product-card" + (fullyOOS ? " oos" : "");
    card.innerHTML = `
      <a href="${productUrl}" class="product-card-img">
        <img src="${p.img}" alt="${p.name}" loading="lazy" />
      </a>
      <div class="product-card-body">
        <a href="${productUrl}" class="product-card-name">${p.name}</a>
        ${priceHTML}
        <button class="product-card-btn add-to-cart"
          ${fullyOOS ? "disabled" : ""}
          data-id="${p.id}"
          data-name="${p.name}"
          data-img="${p.img}"
          data-price-min="${p.priceMin ?? ""}"
          data-price-max="${p.priceMax ?? ""}">
          ${fullyOOS ? "Немає в наявності" : "Додати в кошик"}
        </button>
      </div>`;
    return card;
  }

  function renderProducts(products) {
    productGrid.innerHTML = "";
    if (!products || products.length === 0) {
      productGrid.innerHTML = '<p class="empty-text">Нічого не знайдено</p>';
      productsCount.textContent = "";
      return;
    }
    productsCount.textContent = `${products.length} товарів`;
    products.forEach((p) => productGrid.appendChild(renderProductCard(p)));
  }

  // ─── Search ──────────────────────────────────────────────────────────────
  searchForm.addEventListener("submit", (e) => {
    e.preventDefault();
    const q = searchInput.value.trim();
    if (q) doSearch(q);
  });

  searchInput.addEventListener("input", () => {
    const q = searchInput.value.trim();
    if (!q) {
      if (currentView === "products" && !activeCatPath) showView("welcome");
      if (searchTimer) clearTimeout(searchTimer);
      return;
    }
    if (searchTimer) clearTimeout(searchTimer);
    searchTimer = setTimeout(() => doSearch(q), 400);
  });

  async function doSearch(query) {
    showView("products");
    activeCatPath = null;
    clearActiveCat();
    productsTitle.textContent = `Результати для «${query}»`;
    productsCount.textContent = "";
    productGrid.innerHTML = '<p class="loading-text">Пошук...</p>';

    try {
      const selectedShops = getSelectedShops();
      let url = `/search?q=${encodeURIComponent(query)}`;
      if (selectedShops.length > 0) url += `&shops=${selectedShops.join(",")}`;
      const res = await fetch(url);
      const data = await res.json();
      renderProducts(data.products);
    } catch (err) {
      console.error("Search error:", err);
      productGrid.innerHTML = '<p class="empty-text">Помилка при пошуку</p>';
    }
  }

  // ─── Cart toggle ─────────────────────────────────────────────────────────
  cartToggle.addEventListener("click", () => {
    if (currentView === "cart") {
      showView(previousView === "cart" ? "welcome" : previousView);
    } else {
      showView("cart");
      renderCart();
    }
  });

  // ─── Sidebar (mobile) ───────────────────────────────────────────────────
  function openSidebar() {
    sidebar.classList.add("open");
    sidebarBackdrop.classList.add("open");
  }

  function closeSidebar() {
    sidebar.classList.remove("open");
    sidebarBackdrop.classList.remove("open");
  }

  menuToggle.addEventListener("click", openSidebar);
  sidebarBackdrop.addEventListener("click", closeSidebar);
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && sidebar.classList.contains("open")) closeSidebar();
  });

  // ─── Catalog tree ────────────────────────────────────────────────────────
  const catalogTree = document.getElementById("catalog-tree");

  async function loadCatalog() {
    try {
      const res = await fetch("/api/categories");
      if (!res.ok) throw new Error("HTTP " + res.status);
      const data = await res.json();
      catalogTree.innerHTML = "";
      renderTree(data.categories || [], catalogTree, 0);
    } catch (err) {
      console.error("Catalog load error:", err);
      catalogTree.innerHTML =
        '<li class="catalog-loading">Не вдалося завантажити</li>';
    }
  }

  function renderTree(nodes, container, depth) {
    nodes.forEach((node) => {
      const hasChildren = node.children && node.children.length > 0;
      const li = document.createElement("li");
      li.className = "cat-item";
      li.style.paddingLeft = 14 + depth * 16 + "px";
      li.dataset.path = node.path;

      const row = document.createElement("div");
      row.className = "cat-row";

      if (hasChildren) {
        const toggle = document.createElement("button");
        toggle.className = "cat-toggle";
        toggle.textContent = "▸";
        toggle.type = "button";
        row.appendChild(toggle);
      } else {
        const spacer = document.createElement("span");
        spacer.className = "cat-spacer";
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
        childrenUl.className = "cat-children";
        childrenUl.style.display = "none";
        renderTree(node.children, childrenUl, depth + 1);
        container.appendChild(childrenUl);
      }

      if (hasChildren && childrenUl) {
        const toggle = row.querySelector(".cat-toggle");
        toggle.addEventListener("click", (e) => {
          e.stopPropagation();
          const isOpen = childrenUl.style.display !== "none";
          childrenUl.style.display = isOpen ? "none" : "block";
          toggle.textContent = isOpen ? "▸" : "▾";
          toggle.classList.toggle("open", !isOpen);
        });
      }

      const clickHandler = (e) => {
        e.stopPropagation();
        if (node.count > 0) {
          setActiveCat(li, node.path);
          loadCatalogProducts(node.path, node.name);
          closeSidebar();
        }
      };
      nameSpan.addEventListener("click", clickHandler);
      countSpan.addEventListener("click", clickHandler);
    });
  }

  function clearActiveCat() {
    activeCatPath = null;
    catalogTree
      .querySelectorAll(".cat-item.active")
      .forEach((el) => el.classList.remove("active"));
  }

  function setActiveCat(li, path) {
    clearActiveCat();
    activeCatPath = path;
    li.classList.add("active");
  }

  async function loadCatalogProducts(path, displayName) {
    showView("products");
    searchInput.value = "";
    productsTitle.textContent = displayName;
    productsCount.textContent = "";
    productGrid.innerHTML = '<p class="loading-text">Завантаження...</p>';

    try {
      const selectedShops = getSelectedShops();
      let url = `/api/catalog?path=${encodeURIComponent(path)}`;
      if (selectedShops.length > 0)
        url += `&shops=${encodeURIComponent(selectedShops.join(","))}`;
      const res = await fetch(url);
      if (!res.ok) throw new Error("HTTP " + res.status);
      const data = await res.json();
      renderProducts(data.products);
    } catch (err) {
      console.error("Catalog products error:", err);
      productGrid.innerHTML =
        '<p class="empty-text">Помилка при завантаженні категорії</p>';
    }
  }

  loadCatalog();

  // ─── Shop Picker ─────────────────────────────────────────────────────────
  async function fetchVariants(unifiedName) {
    const res = await fetch(
      `/api/variants/${encodeURIComponent(unifiedName)}`
    );
    if (!res.ok) throw new Error("Failed to fetch variants");
    return res.json();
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
    popup.innerHTML =
      '<div class="shop-picker-loading">Завантаження...</div>';
    document.body.appendChild(popup);
    positionPopup(popup, btn);

    try {
      const data = await fetchVariants(cartItem.name);
      const variants = data.variants || [];

      if (variants.length === 0) {
        popup.innerHTML =
          '<p class="shop-picker-empty">Варіанти не знайдені</p>';
        return;
      }

      popup.innerHTML = `
        <div class="shop-picker-header">
          <span>Обрати магазин</span>
          <button class="shop-picker-close">✕</button>
        </div>
        <div class="shop-picker-list">
          ${variants
            .map((v) => {
              const outOfStock =
                v.inStock === false || v.newprice == null;
              const priceLine = outOfStock
                ? '<span class="shop-variant-price" style="color:var(--color-danger)">Немає в наявності</span>'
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
            </button>`;
            })
            .join("")}
        </div>`;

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
      popup.innerHTML =
        '<p class="shop-picker-error">Помилка завантаження</p>';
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
      const btn = e.target;
      const productId = btn.dataset.id;
      const productName = btn.dataset.name;
      const productImg = btn.dataset.img;
      const priceMin = btn.dataset.priceMin;
      const priceMax = btn.dataset.priceMax;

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
      updateCartBadge();
      if (currentView === "cart") renderCart();
      btn.textContent = "Додано ✓";
      setTimeout(() => (btn.textContent = "Додати в кошик"), 800);
    }

    if (e.target.classList.contains("cart-remove")) {
      if (!confirm("Видалити товар з кошика?")) return;
      const id = e.target.dataset.id;
      let cart = JSON.parse(localStorage.getItem("cart")) || [];
      cart = cart.filter((item) => item.id !== id);
      localStorage.setItem("cart", JSON.stringify(cart));
      updateCartBadge();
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
        updateCartBadge();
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

  // ─── Cart total ──────────────────────────────────────────────────────────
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
        total += item.newprice * qty;
      } else if (item.inStock === false || item.priceMin == null) {
        oosCount++;
      } else {
        total += (parseFloat(item.priceMin) || 0) * qty;
        missingShop = true;
      }
    });

    cartTotalValue.textContent = `${total.toFixed(2)} ₴`;
    let note = "";
    if (missingShop) {
      note =
        "* Для товарів без обраного магазину використано мінімальну ціну.";
    }
    if (oosCount > 0) {
      note +=
        (note ? " " : "") +
        `* ${oosCount} товар(ів) немає в наявності — не враховано.`;
    }
    cartTotalNote.textContent = note;
    cartTotalBar.style.display = "block";
  }

  function renderCart() {
    const cart = JSON.parse(localStorage.getItem("cart")) || [];
    cartGrid.innerHTML = "";

    if (cart.length === 0) {
      cartGrid.innerHTML = '<p class="cart-empty">Кошик порожній</p>';
      renderTotal([]);
      return;
    }

    cart.forEach((item) => {
      let priceDisplay;
      if (item.newprice != null) {
        priceDisplay = item.oldprice
          ? `<s>${item.oldprice}₴</s> ${item.newprice}₴`
          : `${item.newprice}₴`;
      } else if (item.inStock === false || item.priceMin == null) {
        priceDisplay = '<span class="oos-label">Немає в наявності</span>';
      } else {
        priceDisplay =
          item.priceMin === item.priceMax
            ? `${item.priceMin} грн`
            : `Від ${item.priceMin}₴ до ${item.priceMax}₴`;
      }

      const shopIconHtml = item.shopicon
        ? `<img class="cart-shop-icon" src="${item.shopicon}" alt="shop" />`
        : '<span class="cart-shop-icon-placeholder">🏪</span>';

      const card = document.createElement("div");
      card.className = "cart-card";
      card.innerHTML = `
        <a href="/product/${encodeURIComponent(item.name)}">
          <img class="cart-card-img" src="${item.img || "/static/placeholder.png"}" alt="${item.name}" />
        </a>
        <div class="cart-card-body">
          <div class="cart-card-top">
            <h4>${item.name}</h4>
            <button class="shop-picker-btn" data-id="${item.id}" title="Обрати магазин">
              ${shopIconHtml}
              <span class="shop-picker-label">${item.shopicon ? "Змінити" : "Магазин"}</span>
            </button>
          </div>
          <p class="price">${priceDisplay}</p>
          <div class="cart-qty-row">
            <button class="cart-qty" data-id="${item.id}" data-delta="-1">−</button>
            <span>${item.qty}</span>
            <button class="cart-qty" data-id="${item.id}" data-delta="1">+</button>
          </div>
          <button class="cart-remove" data-id="${item.id}">Видалити</button>
        </div>`;
      cartGrid.appendChild(card);
    });

    renderTotal(cart);
  }

  clearBtn.addEventListener("click", () => {
    if (!confirm("Очистити весь кошик?")) return;
    localStorage.removeItem("cart");
    updateCartBadge();
    renderCart();
  });

  // ─── Expose helpers for priceComparison.js ───────────────────────────────
  window.cartHelpers = {
    getSelectedShops,
    renderCart,
  };
});
