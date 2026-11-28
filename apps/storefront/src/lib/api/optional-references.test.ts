import { describe,it,expect } from "vitest";
import { parseProduct } from "./product-dto";
import { parseCart } from "./cart";
import { parseFavorites } from "./favorites";
import { cartItem,cartResponse } from "@/test/cart-fixtures";
import { favoriteProduct,favoriteResponse } from "@/test/favorites-fixtures";

describe("absent product references",()=>{
 it("accepts real nulls in a product, cart and favorite group",()=>{
  const product=favoriteProduct("p01",{manufacturer:null,brand:null});
  expect(parseProduct(product).manufacturer).toBeNull();
  expect(parseCart(cartResponse({...cartItem(),product})).groups[0].manufacturer).toBeNull();
  expect(parseFavorites(favoriteResponse(product)).groups[0].manufacturer).toBeNull();
 });
 it("renders an unavailable cart draft with no category or sale price",()=>{
  const product=favoriteProduct("p01",{manufacturer:null,brand:null,category:null,priceMinor:0});
  const cart=cartResponse({...cartItem(),product,available:0,lineTotalMinor:0,issue:"Товар больше не продаётся"});
  expect(parseCart(cart).items[0].product.category).toBeNull();
 });
 it("still rejects malformed present dictionaries",()=>{
  expect(()=>parseProduct({...favoriteProduct(),manufacturer:{}})).toThrow();
 });
});
